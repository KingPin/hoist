package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/state"
)

// Check compares registry metadata in plan order without using the live update path.
func Check(ctx context.Context, plan []PlanEntry, limit int, lookup func(context.Context, docker.Service, string) (string, error), progress func(Progress)) []Result {
	rows := make([]Result, len(plan))
	for i, p := range plan {
		rows[i] = Result{PlanEntry: p, progress: progress}
	}
	batches(rows, limit, func(r *Result) string {
		if r.Status != "" {
			return "skip"
		}
		// The local image ID determines the platform when resolving an index.
		return state.Key(r.Service.Image, r.Service.Current.ID, r.Labels["registry.authfile"])
	}, func(batch []*Result) {
		first := batch[0]
		if first.Status != "" {
			return
		}
		done := first.begin("check")
		id, err := lookup(ctx, first.Service, first.Labels["registry.authfile"])
		done()
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("registry check timed out: %w", err)
		}
		for _, r := range batch {
			r.Checked = true
			r.Duration, r.Candidate.ID, r.Err = first.Duration, id, err
			switch {
			case err != nil:
				r.Status = Unknown
			case id == r.Service.Current.ID:
				r.Status = NoChange
			default:
				r.Status = Available
			}
		}
	})
	return rows
}
