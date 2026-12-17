package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/engine"
	"github.com/KingPin/hoist/v2/internal/notify"
	"github.com/KingPin/hoist/v2/internal/state"
)

func (u *output) inspect(ctx context.Context, c docker.Client, o config.Options) error {
	jsonOut := json.NewEncoder(os.Stdout)
	cfg := u.cfg
	switch cfg.Mode {
	case "show-config":
		values := o.Redacted()
		if cfg.JSON {
			return jsonOut.Encode(values)
		}
		keys := []string{}
		for k := range values {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Printf("%s=%s\n", k, clean(values[k]))
		}
		return nil
	case "doctor":
		checks, err := doctor(ctx, c, o)
		if cfg.JSON {
			return errors.Join(err, jsonOut.Encode(checks))
		}
		return errors.Join(err, printDoctor(os.Stdout, checks, cfg.Quiet))
	case "history":
		history, err := state.Attempts(cfg.Cache)
		if err != nil {
			return err
		}
		history = slices.DeleteFunc(history, func(a state.Attempt) bool {
			return o["ONLY"] != "" && !slices.Contains(strings.Split(o["ONLY"], ","), a.Target) || slices.Contains(strings.Split(o["EXCLUDE"], ","), a.Target)
		})
		if cfg.JSON {
			return jsonOut.Encode(history)
		}
		if len(history) == 0 {
			fmt.Println("No matching update attempts.")
		}
		for _, a := range history {
			fmt.Printf("%s  %-24s  %s → %s  %s %s  %dms  %s\n", a.At.Local().Format(time.DateTime), clean(a.Target), versionOrID(a.OldVersion, a.Previous), versionOrID(a.NewVersion, a.Candidate), human(a.Result), human(a.Recovery), a.DurationMS, clean(a.Failure))
			if cfg.Verbose {
				fmt.Printf("  %s  %s → %s  health=%s\n", clean(a.Image), dash(a.OldVersion), dash(a.NewVersion), dash(a.Health))
			}
		}
		return nil
	case "pending":
		entries, err := notify.Pending(cfg.Cache)
		if err != nil {
			return err
		}
		if cfg.Verbose && len(entries) > 0 {
			events, err := notificationRoutes(ctx, c, o)
			if err != nil {
				return err
			}
			if err := notify.ResolvePending(o, events, entries); err != nil {
				return err
			}
		}
		if cfg.JSON {
			return jsonOut.Encode(entries)
		}
		if len(entries) == 0 {
			fmt.Println("No pending notifications.")
		}
		for _, e := range entries {
			if cfg.Verbose {
				fmt.Println(clean(e.Container), clean(e.Channel), clean(human(e.Status)), versionOrID("", e.NewID), "·", e.Route)
			} else {
				fmt.Println(clean(e.Container), clean(e.Channel), clean(human(e.Status)), clean(e.NewID))
			}
		}
		return nil
	}
	services, err := c.Discover(ctx)
	if err != nil {
		return u.report([]serviceView{}, 0, err)
	}
	plan := engine.Plan(services, o, time.Now())
	u.discovered = len(services)
	stop := func() {}
	if cfg.Mode != "list" {
		stop = u.monitor()
		engine.Readiness(ctx, c, plan, cfg.Parallel, u.progress)
	}
	views := make([]serviceView, 0, len(plan))
	var digests map[string]string
	if cfg.Mode == "list" && cfg.Verbose {
		digests, err = notify.Digests(cfg.Cache)
		if err != nil {
			return err
		}
	}
	var records map[string]state.Record
	var interrupted error
	if cfg.Mode == "explain" || cfg.Mode == "dry-run" {
		records, interrupted = state.Pending(cfg.Cache)
		if errors.Is(interrupted, os.ErrNotExist) {
			interrupted = nil
		}
		err = errors.Join(err, interrupted)
	}
	var checks []engine.Result
	if cfg.Mode == "check" {
		if cfg.Verbose && !cfg.JSON {
			u.log(slog.LevelDebug, fmt.Sprintf("Parallelism: %d", cfg.Parallel))
		}
		c.OnCheck = func(s docker.Service, method string) {
			target := s.Project + "/" + s.Name
			u.checkMethod(target, method)
			if cfg.Verbose && !cfg.JSON {
				u.log(slog.LevelDebug, clean(target)+": "+method)
			}
		}
		checks = engine.Check(ctx, plan, cfg.Parallel, c.Check, u.progress)
	}
	stop()
	for i, p := range plan {
		r := engine.Result{PlanEntry: p}
		if checks != nil {
			r = checks[i]
		} else if r.Status == "" {
			r.Status = engine.Ready
			if cfg.Mode == "list" {
				r.Status = engine.Eligible
			}
		}
		if r.Err != nil {
			err = errors.Join(err, engine.ServiceError{Target: r.Target(), Err: r.Err})
		}
		v := describe(r, cfg.Verbose, o)
		if (cfg.Mode == "explain" || cfg.Mode == "dry-run") && r.Status == engine.Ready {
			if cfg.Mode == "explain" {
				switch {
				case r.Update && r.Notify:
					v.Reason = "Update enabled, notifications enabled"
				case r.Update:
					v.Reason = "Update enabled, notifications disabled"
				default:
					v.Reason = "Notifications only"
				}
			}
			if !engine.InWindow(o["MAINTENANCE_WINDOW"], time.Now().Format("15:04")) {
				v.Status = engine.OutsideWindow
				v.Reason = "outside the maintenance window"
			}
			if interrupted != nil {
				v.Status = engine.Blocked
				v.Reason = "Recovery check failed. Run hoist --doctor"
			} else if rec := records[p.Key]; rec.Phase != "" {
				v.Reason = strings.TrimPrefix(v.Reason+". Recovery state is "+human(rec.Phase), ". ")
			}
			if cfg.Mode == "explain" && r.Update && v.Status == engine.Ready {
				v.Reason += ". Candidate and group checks require a live run."
			}
		}
		if len(digests) > 0 {
			v.Cached = notify.DigestFor(digests, p.Key)
		}
		views = append(views, v)
	}
	return u.report(views, 0, err)
}

func versionOrID(v, id string) string {
	if v != "" {
		return clean(v)
	}
	return fmt.Sprintf("%.12s", dash(strings.TrimPrefix(id, "sha256:")))
}
