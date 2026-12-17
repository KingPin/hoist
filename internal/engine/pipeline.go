package engine

import (
	"sync"
	"sync/atomic"

	"github.com/KingPin/hoist/v2/internal/config"
)

// Keep pulls for each image together. A deployment group becomes runnable as
// soon as every member has a candidate or a terminal decision, in plan order.
func pipeline(rows []Result, cfg config.Runtime, pull, deploy func([]*Result)) {
	type group struct {
		members   []*Result
		remaining atomic.Int64
	}
	groups := make(map[string]*group)
	owner := make(map[*Result]*group, len(rows))
	for i := range rows {
		r := &rows[i]
		key := r.Key
		if name := r.Labels["group"]; name != "" {
			key = "group:" + name
		}
		g := groups[key]
		if g == nil {
			g = &group{}
			groups[key] = g
		}
		g.members = append(g.members, r)
		g.remaining.Add(1)
		owner[r] = g
	}

	limit := min(cfg.Parallel, len(rows))
	slots := make(chan struct{}, limit)
	ready := make(chan []*Result, len(groups))
	var wg sync.WaitGroup
	for range min(cfg.DeployParallel, len(groups)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for group := range ready {
				slots <- struct{}{}
				deploy(group)
				<-slots
			}
		}()
	}
	batches(rows, cfg.PullParallel, func(r *Result) string { return r.Service.Image }, func(batch []*Result) {
		slots <- struct{}{}
		pull(batch)
		<-slots
		for _, r := range batch {
			g := owner[r]
			if g.remaining.Add(-1) == 0 {
				ready <- g.members
			}
		}
	})
	close(ready)
	wg.Wait()
}
