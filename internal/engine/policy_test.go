package engine

import (
	"context"
	"github.com/KingPin/hoist/internal/docker"
	"github.com/KingPin/hoist/internal/state"
	"testing"
	"time"
)

func (f *fake) Stable(ctx context.Context, s docker.Service, d time.Duration, i docker.Image, w time.Duration) error {
	return f.WaitHealthy(ctx, s, d, i)
}
func (f *fake) Local(ctx context.Context, id string) (docker.Image, error) {
	return docker.Image{ID: id}, nil
}
func (f *fake) Keep(context.Context, docker.Image, string) error   { return nil }
func (f *fake) Forget(context.Context, docker.Image, string) error { return nil }
func TestSafety(t *testing.T) {
	f, o := fixture(t)
	ctx := context.Background()
	l := f.services[0].Labels
	l["com.sumguy.hoist.min_age"] = "24h"
	r, err := Run(ctx, f, o)
	if err != nil || r[0].Status != "minimum_age" || f.deploys.Load() != 0 {
		t.Fatal("minimum age bypassed", err)
	}
	delete(l, "com.sumguy.hoist.min_age")
	f.services[0].Replicas[0].Health = "unhealthy"
	o["BLOCK_UNHEALTHY"] = "true"
	if _, err = Run(ctx, f, o); err == nil || f.deploys.Load() != 0 {
		t.Fatal("unhealthy before deploy")
	}
	f.services[0].Replicas[0].Health = "healthy"
	l["com.sumguy.hoist.strategy"] = "rolling"
	if _, err = Run(ctx, f, o); err == nil || f.deploys.Load() != 0 {
		t.Fatal("silently ignored rolling")
	}
	delete(l, "com.sumguy.hoist.strategy")
	l["com.sumguy.hoist.cooldown"] = "1h"
	if _, err = Run(ctx, f, o); err != nil {
		t.Fatal(err)
	}
	r, err = Run(ctx, f, o)
	if err != nil || r[0].Status != "cooldown" || f.deploys.Load() != 2 {
		t.Fatal(err)
	}
}
func TestManual(t *testing.T) {
	f, o := fixture(t)
	ctx := context.Background()
	o["KEEP_PREVIOUS_IMAGES"] = "2"
	if _, err := Run(ctx, f, o); err != nil {
		t.Fatal(err)
	}
	o["ROLLBACK"] = "a/a"
	if _, err := Run(ctx, f, o); err == nil {
		t.Fatal("unrelated running image")
	}
	f.services[0].Current.ID = "new"
	r, err := Run(ctx, f, o)
	if err != nil || len(r) != 1 || r[0].Status != "manual_rollback" || r[0].Candidate.ID != "old" {
		t.Fatal(err, r)
	}
	f.services[0].Current.ID = "old"
	delete(o, "ROLLBACK")
	r, err = Run(ctx, f, o)
	if err == nil || r[0].Status != "known_bad" {
		t.Fatal("rollback undone")
	}
	o["RETRY"] = "a/a"
	if _, err = Run(ctx, f, o); err != nil {
		t.Fatal(err)
	}
	a, err := state.Attempts(o["CACHE_LOCATION"])
	if err != nil || len(a) < 4 {
		t.Fatal(a, err)
	}
}

func TestProgressAndHistory(t *testing.T) {
	f, o := fixture(t)
	o["PARALLEL"] = "1"
	events := []string{}
	rows, err := Run(context.Background(), f, o, func(e Progress) { events = append(events, e.Stage) })
	if err != nil || len(events) < 6 || events[0] != "discovered" || rows[0].Duration == 0 {
		t.Fatal(events, err)
	}
	e := rows[0].Event()
	if e.Replicas != 1 || e.Project != "a" || e.Health != "verified" {
		t.Fatal(e)
	}
}
