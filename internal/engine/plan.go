// Package engine plans service updates before allowing any deployment.
package engine

import (
	"errors"
	"log"
	"strings"
	"time"

	"github.com/KingPin/hoist/internal/config"
	"github.com/KingPin/hoist/internal/docker"
	"github.com/KingPin/hoist/internal/state"
)

type PlanEntry struct {
	policy         policy
	Service        docker.Service
	Key            string
	Labels         map[string]string
	Update, Notify bool
	Selected       []string
	Candidate      docker.Image
	Status         string
	Err            error
}

func (p *PlanEntry) fail(err error) { p.Status = "update_failed"; p.Err = err }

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
			p.Status = "skipped"
		case s.Name == "":
			p.Status = "not_compose_managed"
		case s.Invalid != "":
			p.fail(errors.New(s.Invalid))
		case len(selected) != len(s.Replicas):
			p.fail(errors.New("partial replica selection"))
		case paused(l["pause_until"], now):
			p.Status = "paused"
		}
		if p.Status == "" {
			if err := p.safety(cfg); err != nil {
				p.fail(err)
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
