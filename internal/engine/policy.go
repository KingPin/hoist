package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/state"
)

func (p PlanEntry) Target() string {
	if p.Service.Name == "" {
		return p.Selected[0]
	}
	return p.Service.Project + "/" + p.Service.Name
}

func (p PlanEntry) Health() string {
	health := "healthy"
	for _, rep := range p.Service.Replicas {
		if rep.Health == "unhealthy" || rep.Status != "" && rep.Status != "running" {
			return "unhealthy"
		}
		if rep.Health == "starting" {
			health = "starting"
		} else if rep.Health == "" && health != "starting" {
			health = "running"
		}
	}
	return health
}

type policy struct{ age, cooldown, stable time.Duration }

func (p *PlanEntry) safety(cfg config.Runtime) error {
	if !p.Update {
		return nil
	}
	switch p.Labels["strategy"] {
	case "", "recreate":
	default:
		return errors.New("unsupported strategy: Compose cannot guarantee rolling availability")
	}
	if _, ok := p.Labels["max_unavailable"]; ok {
		return errors.New("max_unavailable requires rolling support")
	}
	p.policy = policy{cfg.MinAge, cfg.Cooldown, cfg.Stabilize}
	for k, d := range map[string]*time.Duration{"min_age": &p.policy.age, "cooldown": &p.policy.cooldown, "healthcheck.stabilize": &p.policy.stable} {
		if raw, ok := p.Labels[k]; ok {
			v, err := time.ParseDuration(raw)
			if err != nil || v < 0 || v > 365*24*time.Hour {
				return fmt.Errorf("invalid %s duration", k)
			}
			*d = v
		}
	}
	if cfg.BlockUnhealthy && p.Health() == "unhealthy" && cfg.Mode != "rollback" {
		return errors.New("service is already unhealthy")
	}
	return nil
}

func manual(plan []PlanEntry, cfg config.Runtime) ([]PlanEntry, error) {
	var matches []PlanEntry
	for _, p := range plan {
		if p.Target() == cfg.Target {
			matches = append(matches, p)
		}
	}
	if len(matches) != 1 || !matches[0].Update || matches[0].Service.Name == "" {
		return nil, errors.New("require one unambiguous update-enabled project/service")
	}
	p := matches[0]
	if p.Status != "" {
		return nil, fmt.Errorf("manual operation blocked: %s (%v)", p.Status, p.Err)
	}
	if cfg.Mode == "retry" && p.Labels["group"] != "" {
		// Preflight peers, but never apply an unrequested sibling.
		for _, peer := range plan {
			if peer.Key != p.Key && peer.Labels["group"] == p.Labels["group"] {
				matches = append(matches, peer)
			}
		}
	}
	return matches, nil
}

func (r *Result) previous(ctx context.Context, c client) error {
	a := r.history.LastSuccess
	if a == nil || a.Image != r.Service.Image || a.Candidate != r.Service.Current.ID || a.Previous == "" || a.Previous == a.Candidate {
		return errors.New("no verified previous deployment matching current image")
	}
	if r.suppressed.Candidate == a.Previous {
		return errors.New("rollback target suppressed, use --retry after resolving the failure")
	}
	old, err := c.Local(ctx, a.Previous)
	if err != nil {
		return err
	}
	r.Candidate = old
	return nil
}

func (r *Result) hold(cfg config.Runtime, now time.Time) error {
	h := &r.history
	if r.policy.age > 0 {
		if h.Observed != r.Candidate.ID {
			h.Observed = r.Candidate.ID
			h.FirstSeen = now
			if err := h.Write(cfg.Cache, r.Key); err != nil {
				return err
			}
		}
		if now.Sub(h.FirstSeen) < r.policy.age {
			r.Status = MinimumAge
			return nil
		}
	}
	if r.policy.cooldown > 0 && now.Sub(h.LastUpdate) < r.policy.cooldown {
		r.Status = Cooldown
	}
	return nil
}

func (r *Result) retention(ctx context.Context, c client, cfg config.Runtime, add bool) error {
	h := &r.history
	now := time.Now()
	if add && cfg.Keep > 0 {
		id := r.Service.Current.ID
		if err := c.Keep(ctx, r.Service.Current, tag(r.Key, id)); err != nil {
			return err
		}
		h.Retained = slices.DeleteFunc(h.Retained, func(v state.Retained) bool { return v.ID == id })
		h.Retained = append([]state.Retained{{ID: id, At: now}}, h.Retained...)
		return h.Write(cfg.Cache, r.Key)
	}
	if add {
		return nil
	}
	changed := false
	for len(h.Retained) > 0 {
		i := len(h.Retained) - 1
		v := h.Retained[i]
		if i < cfg.Keep && (cfg.RetentionDays == 0 || now.Sub(v.At) < time.Duration(cfg.RetentionDays)*24*time.Hour) {
			break
		}
		if err := c.Forget(ctx, docker.Image{ID: v.ID}, tag(r.Key, v.ID)); err != nil {
			return err
		}
		h.Retained = h.Retained[:i]
		changed = true
	}
	if changed {
		return h.Write(cfg.Cache, r.Key)
	}
	return nil
}
func tag(key, id string) string { return "hoist-retained:" + state.Key(key, id) }

func (r *Result) record(dir string) error {
	s := r.Service
	a := state.Attempt{At: time.Now().UTC(), Target: r.Target(), Image: s.Image, Previous: s.Current.ID, Candidate: r.Candidate.ID, OldVersion: s.Current.Version, NewVersion: r.Candidate.Version, Result: string(r.Status), Recovery: r.Recovery, Health: r.VerifiedHealth, DurationMS: r.Duration.Milliseconds()}
	if r.Err != nil {
		a.Failure = strings.ReplaceAll(r.Err.Error(), "\n", " ")
	}
	r.history.Add(a)
	return r.history.Write(dir, r.Key)
}
