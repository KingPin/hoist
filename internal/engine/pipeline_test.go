package engine

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KingPin/hoist/internal/config"
)

func TestFleetPipeline(t *testing.T) {
	rows := make([]Result, 120)
	for i := range rows {
		r := &rows[i]
		r.Key = fmt.Sprint(i)
		r.Service.Image = fmt.Sprint(i % 60)
		if i == 0 || i == 2 {
			r.Labels = map[string]string{"group": "pair"}
		}
	}
	var active, pulls, deploys, applied atomic.Int32
	fast := make(chan struct{})
	pipeline(rows, config.Runtime{Parallel: 4, PullParallel: 2, DeployParallel: 1}, func(batch []*Result) {
		defer active.Add(-1)
		if active.Add(1) > 2 {
			t.Error("too many pulls")
		}
		pulls.Add(1)
		if len(batch) != 2 {
			t.Error("image not shared")
		}
		if batch[0].Key == "0" {
			select {
			case <-fast:
			case <-time.After(3 * time.Second):
				t.Error("unrelated deployment waited for slow pull")
			}
		}
		for _, r := range batch {
			r.Candidate.ID = "verified"
		}
	}, func(batch []*Result) {
		defer deploys.Add(-1)
		if deploys.Add(1) > 1 {
			t.Error("too many deployments")
		}
		if batch[0].Key == "1" {
			close(fast)
		}
		if batch[0].Key == "0" && (len(batch) != 2 || batch[1].Key != "2") {
			t.Error("split or reordered group")
		}
		for _, r := range batch {
			if r.Candidate.ID != "verified" {
				t.Error("deployed before all candidates available")
			}
			applied.Add(1)
		}
	})
	if applied.Load() != 120 || pulls.Load() != 60 {
		t.Fatal(applied.Load(), pulls.Load())
	}
}
