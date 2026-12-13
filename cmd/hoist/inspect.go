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

	"github.com/KingPin/hoist/internal/config"
	"github.com/KingPin/hoist/internal/docker"
	"github.com/KingPin/hoist/internal/engine"
	"github.com/KingPin/hoist/internal/notify"
	"github.com/KingPin/hoist/internal/state"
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
		if cfg.JSON {
			return jsonOut.Encode(entries)
		}
		if len(entries) == 0 {
			fmt.Println("No pending notifications.")
		}
		for _, e := range entries {
			fmt.Println(clean(e.Container), clean(e.Channel), human(e.Status), clean(e.NewID))
		}
		return nil
	}
	services, err := c.Discover(ctx)
	if err != nil {
		return u.report([]serviceView{}, 0, err)
	}
	plan := engine.Plan(services, o, time.Now())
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
	var checks []engine.Result
	if cfg.Mode == "check" {
		if cfg.Verbose && !cfg.JSON {
			u.log(slog.LevelDebug, fmt.Sprintf("Parallelism: %d", cfg.Parallel))
			c.OnCheck = func(s docker.Service, method string) {
				u.log(slog.LevelDebug, clean(s.Project+"/"+s.Name)+": "+method)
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
			err = errors.Join(err, fmt.Errorf("%s: %w", r.Target(), r.Err))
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
			rec, e := state.Load(cfg.Cache, p.Key)
			if e != nil {
				return e
			}
			if rec.Phase != "" {
				v.Reason = strings.TrimPrefix(v.Reason+". Recovery state is "+human(rec.Phase), ". ")
				if rec.Phase != "known_bad" {
					v.Status = engine.Blocked
					err = errors.Join(err, fmt.Errorf("%s: interrupted deployment", r.Target()))
				}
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
