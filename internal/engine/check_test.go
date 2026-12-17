package engine

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KingPin/hoist/v2/internal/docker"
)

func TestParallelRegistryChecks(t *testing.T) {
	entry := func(name, current, auth string) PlanEntry {
		return PlanEntry{Service: docker.Service{Name: name, Image: "app", Current: docker.Image{ID: current}}, Labels: map[string]string{"registry.authfile": auth}}
	}
	plan := []PlanEntry{entry("a", "one", ""), entry("b", "two", ""), entry("c", "one", ""), entry("d", "one", "private"), {Status: Paused}}
	var active, calls, peak, events atomic.Int32
	both := make(chan struct{})
	lookup := func(ctx context.Context, s docker.Service, auth string) (string, error) {
		n := active.Add(1)
		defer active.Add(-1)
		if n == 2 && peak.CompareAndSwap(0, 2) {
			close(both)
		}
		if n > 2 {
			t.Error("parallel limit exceeded")
		}
		calls.Add(1)
		select {
		case <-both:
		case <-ctx.Done():
			t.Error("checks ran sequentially")
		}
		if auth != "" {
			return "", context.DeadlineExceeded
		}
		return "one", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rows := Check(ctx, plan, 2, lookup, func(e Progress) {
		if e.Stage == "check" {
			events.Add(1)
		}
	})
	for i, want := range []Outcome{NoChange, Available, NoChange, Unknown, Paused} {
		if rows[i].Checked != (want != Paused) || rows[i].Status != want || rows[i].Service.Name != plan[i].Service.Name {
			t.Fatal(i, rows[i])
		}
	}
	if calls.Load() != 3 || events.Load() != 6 || !errors.Is(rows[3].Err, context.DeadlineExceeded) || !strings.Contains(rows[3].Err.Error(), "timed out") {
		t.Fatal(calls.Load(), events.Load(), rows[3].Err)
	}
}
