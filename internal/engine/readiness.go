package engine

import (
	"context"
	"errors"

	"github.com/KingPin/hoist/v2/internal/docker"
)

type preflightClient interface {
	Preflight(context.Context, *docker.Service) error
}

func (p *PlanEntry) block(err error) { p.Status = Blocked; p.Err = err }

func batchPreflight(c preflightClient) func(context.Context, *docker.Service) error {
	if b, ok := c.(interface {
		PreflightBatch() func(context.Context, *docker.Service) error
	}); ok {
		return b.PreflightBatch()
	}
	return c.Preflight
}

func (r *Result) preflight(ctx context.Context, check func(context.Context, *docker.Service) error, mode string) {
	if err := validate(r, mode == "rollback"); err != nil {
		r.block(err)
		return
	}
	done := r.begin("preflight")
	err := check(ctx, &r.Service)
	done()
	if errors.Is(err, docker.ErrLocalBuild) && mode != "rollback" && mode != "retry" {
		r.Status = LocalBuild
	} else if err != nil {
		r.block(err)
	}
}

// Readiness applies the same local gates as a live run without pulling images,
// touching state or making candidate decisions. Empty status can proceed to Check.
func Readiness(ctx context.Context, c preflightClient, plan []PlanEntry, limit int, observers ...func(Progress)) {
	rows := make([]Result, len(plan))
	for i, p := range plan {
		rows[i].PlanEntry = p
		if len(observers) > 0 {
			rows[i].progress = observers[0]
		}
	}
	batches(rows, limit, func(r *Result) string { return r.Service.Project }, func(batch []*Result) {
		preflight := batchPreflight(c)
		for _, r := range batch {
			if r.Status == "" {
				r.preflight(ctx, preflight, "")
			}
		}
	})
	held := map[string]bool{}
	for i, r := range rows {
		plan[i] = r.PlanEntry
		if group := r.Labels["group"]; group != "" && (r.Err != nil || r.Status.blocksGroup()) {
			held[group] = true
		}
	}
	for i, p := range plan {
		if p.Status == "" && p.Update && held[p.Labels["group"]] {
			plan[i].Status = GroupAborted
		}
	}
}
