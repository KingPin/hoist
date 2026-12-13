package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		for _, item := range checks {
			if !cfg.Quiet || item.Status != "ok" {
				fmt.Printf("%-8s %-18s %s\n", item.Status, clean(item.Check), clean(item.Detail))
			}
		}
		return err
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
	views := make([]serviceView, 0, len(plan))
	var digests map[string]string
	if cfg.Mode == "list" && cfg.Verbose {
		digests, err = notify.Digests(cfg.Cache)
		if err != nil {
			return err
		}
	}
	for _, p := range plan {
		r := engine.Result{PlanEntry: p}
		if r.Status == "" {
			r.Status = engine.Eligible
			if cfg.Mode == "check" {
				start := time.Now()
				id, e := c.Check(ctx, p.Service, p.Labels["registry.authfile"])
				r.Duration = time.Since(start)
				switch {
				case e != nil:
					r.Status = engine.Unknown
					r.Err = e
				case id == p.Service.Current.ID:
					r.Status = engine.NoChange
				default:
					r.Status = engine.Available
				}
				r.Candidate.ID = id
			}
		}
		if r.Err != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", r.Target(), r.Err))
		}
		v := describe(r, cfg.Verbose)
		if cfg.Mode == "explain" && r.Status == engine.Eligible {
			switch {
			case r.Update && r.Notify:
				v.Reason = "Update enabled, notifications enabled"
			case r.Update:
				v.Reason = "Update enabled, notifications disabled"
			default:
				v.Reason = "Notifications only"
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
				v.Reason += ". Recovery state is " + human(rec.Phase)
			}
			if r.Update {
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
