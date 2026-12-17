// Package engine plans service updates before allowing any deployment.
package engine

import (
	"errors"
	"log"
	"strings"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/state"
)

type PlanEntry struct {
	policy         policy
	HoldUntil      time.Time
	Service        docker.Service
	Key            string
	Labels         map[string]string
	Update, Notify bool
	Selected       []string
	Candidate      docker.Image
	Status         Outcome
	Err            error
}

func (p *PlanEntry) fail(err error) { p.Status = UpdateFailed; p.Err = err }

func InWindow(w, now string) bool {
	if w == "" {
		return true
	}
	start, end := w[:5], w[6:]
	if start <= end {
		return now >= start && now < end
	}
	return now >= start || now < end
}

func labels(raw map[string]string, tag string) map[string]string {
	out := map[string]string{}
	if tag != "" && !strings.HasPrefix(tag, ".") {
		tag = "." + tag
	}
	legacy := "org.hotio.pullio" + tag + "."
	for _, key := range strings.Fields("update notify discord.webhook generic.webhook slack.webhook script.update script.notify registry.authfile") {
		if v, ok := raw[legacy+key]; ok {
			out[key] = v
		}
	}
	for k, v := range raw {
		if key, ok := strings.CutPrefix(k, "com.sumguy.hoist"+tag+"."); ok {
			out[key] = v
		}
	}
	return out
}

func paused(until string, now time.Time) bool {
	if until == "" {
		return false
	}
	for _, layout := range []string{time.DateOnly, time.RFC3339, "2006-01-02T15:04:05"} {
		if when, err := time.ParseInLocation(layout, until, now.Location()); err == nil {
			return now.Before(when)
		}
	}
	log.Print("Warning: invalid pause_until ignored")
	return false
}

func filter(value string) map[string]bool {
	names := map[string]bool{}
	for _, name := range strings.Split(value, ",") {
		if name = strings.TrimSpace(name); name != "" {
			names[name] = true
		}
	}
	return names
}

func Plan(services []docker.Service, opts config.Options, now time.Time) []PlanEntry {
	holds, holdErr := state.ReadHolds(opts["CACHE_LOCATION"])
	cfg := opts.Runtime()
	only, exclude := filter(opts["ONLY"]), filter(opts["EXCLUDE"])
	seen := map[string]bool{}
	var plan []PlanEntry
	for _, s := range services {
		var selected []string
		for _, c := range s.Replicas {
			seen[c.Name] = true
			if (opts["ONLY"] == "" || only[c.Name]) && !exclude[c.Name] {
				selected = append(selected, c.Name)
			}
		}
		if len(selected) == 0 {
			continue
		}
		l := labels(s.Labels, opts["TAG"])
		p := PlanEntry{Service: s, Labels: l, Selected: selected, Update: config.True(l["update"]), Notify: config.True(l["notify"]), Key: state.Key(s.Project, s.WorkDir, s.Name)}
		switch {
		case !p.Update && !p.Notify:
			p.Status = Skipped
		case s.Name == "":
			p.Status = NotComposeManaged
		case s.Invalid != "":
			p.block(errors.New(s.Invalid))
		case len(selected) != len(s.Replicas):
			p.block(errors.New("partial replica selection"))
		case holdErr != nil:
			p.block(holdErr)
		case now.Before(holds[p.Key]):
			p.Status = Paused
			p.HoldUntil = holds[p.Key]
		case paused(l["pause_until"], now):
			p.Status = Paused
		}
		if p.Status == "" {
			if err := p.safety(cfg); err != nil {
				p.block(err)
			}
		}
		plan = append(plan, p)
	}
	for flag, names := range map[string]map[string]bool{"only": only, "exclude": exclude} {
		for n := range names {
			if !seen[n] {
				log.Printf("Warning: --%s name %q not found among running containers", flag, n)
			}
		}
	}
	return plan
}

type HoldResult struct {
	Target string     `json:"target"`
	Until  *time.Time `json:"until"`
}

// SetHold requires the same state lock as a live run.
func SetHold(services []docker.Service, o config.Options, now time.Time) (HoldResult, error) {
	cfg := o.Runtime()
	var result HoldResult
	var key string
	for _, s := range services {
		target := s.Project + "/" + s.Name
		if s.Name == "" || s.Project == "" || (s.Name != cfg.Target && target != cfg.Target) {
			continue
		}
		if key != "" {
			return result, errors.New("ambiguous service, specify project/service")
		}
		key = state.Key(s.Project, s.WorkDir, s.Name)
		result.Target = target
	}
	if key == "" {
		return result, errors.New("no matching running Compose service")
	}
	holds, err := state.ReadHolds(cfg.Cache)
	if err != nil {
		return result, err
	}
	for k, until := range holds {
		if !now.Before(until) {
			delete(holds, k)
		}
	}
	if cfg.Mode == "hold" {
		d, err := time.ParseDuration(o["FOR"])
		if err != nil || d <= 0 {
			return result, errors.New("invalid hold duration")
		}
		until := now.Add(d).UTC()
		holds[key] = until
		result.Until = &until
	} else {
		delete(holds, key)
	}
	return result, state.WriteHolds(cfg.Cache, holds)
}
