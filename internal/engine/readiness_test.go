package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/state"
)

type preflightFailure struct {
	*fake
	cause error
}

func (f preflightFailure) Preflight(_ context.Context, s *docker.Service) error {
	if s.Name == "b" {
		return f.cause
	}
	return nil
}

func TestPreflightOutcomes(t *testing.T) {
	for _, tc := range []struct {
		cause  error
		status Outcome
		event  string
	}{
		{docker.ErrLocalBuild, LocalBuild, ""},
		{errors.New("drift"), Blocked, "update_blocked"},
	} {
		f, o := fixture(t)
		f.services[1].Labels["com.sumguy.hoist.notify"] = "true"
		c := preflightFailure{f, tc.cause}
		ctx := context.Background()
		plan := Plan(f.services, o, time.Now())
		Readiness(ctx, c, plan, 4)
		if plan[1].Status != tc.status || plan[0].Status != GroupAborted {
			t.Fatal(plan)
		}
		Check(ctx, plan, 1, func(context.Context, docker.Service, string) (string, error) {
			t.Error("unexpected registry lookup")
			return "", nil
		}, nil)
		rows, err := Run(ctx, c, o)
		if (err != nil) != (tc.status == Blocked) || rows[1].Status != tc.status || rows[1].Event().Status != tc.event || rows[0].Status != GroupAborted || f.deploys.Load() != 0 {
			t.Fatal(rows, err)
		}
		if rows[1].Candidate.ID != "" {
			t.Fatal("unexpected candidate")
		}
		h, err := state.Attempts(o["CACHE_LOCATION"])
		if err != nil || (tc.status == Blocked && (len(h) != 1 || h[0].Result != "blocked")) || (tc.status == LocalBuild && len(h) != 0) {
			t.Fatal(h, err)
		}
		o["ONLY"] = "b"
		rows, err = Run(ctx, c, o)
		if len(rows) != 1 || rows[0].Status != tc.status || (err != nil) != (tc.status == Blocked) {
			t.Fatal(rows, err)
		}
		delete(o, "ONLY")
		for _, op := range []string{"RETRY", "ROLLBACK"} {
			o[op] = "b/b"
			if _, err = Run(ctx, c, o); err == nil || f.deploys.Load() != 0 {
				t.Fatal(op, err)
			}
			delete(o, op)
		}
	}
}
