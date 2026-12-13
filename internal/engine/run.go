package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/KingPin/hoist/internal/config"
	"github.com/KingPin/hoist/internal/docker"
	"github.com/KingPin/hoist/internal/notify"
	"github.com/KingPin/hoist/internal/semver"
	"github.com/KingPin/hoist/internal/state"
)

type client interface {
	Discover(context.Context) ([]docker.Service, error)
	Preflight(context.Context, *docker.Service) error
	Pull(context.Context, docker.Service, string) (docker.Image, error)
	Deploy(context.Context, docker.Service, docker.Image) error
	WaitHealthy(context.Context, docker.Service, time.Duration, docker.Image) error
	Stop(context.Context, docker.Service) error
	Start(context.Context, docker.Service) error
}

type Result struct {
	PlanEntry
	Recovery string
}

func (r Result) Event() notify.Event {
	s := r.Service
	e := notify.Event{Key: r.Key, Labels: r.Labels, Container: r.Selected[0], Image: s.Image, Service: s.Name, WorkDir: s.WorkDir,
		OldID: s.Current.ID, OldVersion: s.Current.Version, OldRevision: s.Current.Revision,
		NewID: r.Candidate.ID, NewVersion: r.Candidate.Version, NewRevision: r.Candidate.Revision}
	if !r.Notify || e.NewID == "" || e.NewID == e.OldID {
		return e
	}
	switch r.Status {
	case "updated":
		e.Status = "update_success"
	case "constraint_blocked":
		e.Status = "update_blocked"
	case "group_aborted":
		e.Status = "update_aborted"
	case "available":
		e.Status = "update_available"
	case "unhealthy", "update_failed", "known_bad":
		e.Status = "update_failure"
	}
	return e
}

// One bounded job per key keeps siblings ordered without holding a worker
// while waiting for another member of the same group.
func batches(rows []Result, limit int, key func(*Result) string, work func([]*Result)) {
	grouped := map[string][]*Result{}
	var keys []string
	for i := range rows {
		r := &rows[i]
		k := key(r)
		if k == "" {
			k = r.Key
		}
		if len(grouped[k]) == 0 {
			keys = append(keys, k)
		}
		grouped[k] = append(grouped[k], r)
	}
	jobs := make(chan []*Result)
	var wg sync.WaitGroup
	for range min(max(limit, 1), len(keys)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for batch := range jobs {
				work(batch)
			}
		}()
	}
	for _, k := range keys {
		jobs <- grouped[k]
	}
	close(jobs)
	wg.Wait()
}

func validate(r *Result) error {
	if v := r.Labels["healthcheck.timeout"]; v != "" {
		n, err := strconv.ParseUint(v, 10, 31)
		if err != nil || n == 0 {
			return errors.New("invalid healthcheck.timeout")
		}
	}
	if cmd := r.Labels["script.update"]; cmd != "" && r.Update {
		args := strings.Fields(cmd)
		if len(args) == 0 || !filepath.IsAbs(args[0]) {
			return errors.New("update hook must be absolute")
		}
		info, err := os.Stat(args[0])
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return errors.New("update hook is not executable")
		}
	}
	return nil
}

func Run(ctx context.Context, c client, o config.Options) ([]Result, error) {
	services, err := c.Discover(ctx)
	if err != nil {
		return nil, err
	}
	plan := Plan(services, o, time.Now())
	rows := make([]Result, len(plan))
	projects := map[string]*sync.Mutex{}
	for i, p := range plan {
		rows[i].PlanEntry = p
		projects[p.Service.Project] = new(sync.Mutex)
	}
	limit, _ := strconv.Atoi(o["PARALLEL"])
	dir := o["CACHE_LOCATION"]
	batches(rows, limit, func(r *Result) string { return r.Service.Project }, func(batch []*Result) {
		for _, r := range batch {
			if r.Status != "" {
				continue
			}
			rec, err := state.Load(dir, r.Key)
			if err == nil && rec.Phase != "" && rec.Phase != "known_bad" {
				err = fmt.Errorf("interrupted %s, verify service before clearing service-%s.json", rec.Phase, r.Key)
			}
			if err == nil {
				err = validate(r)
			}
			if err == nil {
				err = c.Preflight(ctx, &r.Service)
			}
			if err != nil {
				r.fail(err)
			}
		}
	})
	// Different credentials for one tag must not race its pull and inspect.
	batches(rows, limit, func(r *Result) string { return r.Service.Image }, func(batch []*Result) {
		type pull struct {
			image docker.Image
			err   error
		}
		cache := map[[2]string]pull{}
		for _, r := range batch {
			if r.Status != "" {
				continue
			}
			auth := r.Labels["registry.authfile"]
			key := [2]string{r.Service.PullKey(), auth}
			v, ok := cache[key]
			if !ok || key[0] == "" {
				v.image, v.err = c.Pull(ctx, r.Service, auth)
				cache[key] = v
			}
			if v.err != nil {
				r.fail(v.err)
				continue
			}
			if v.image.ID == "" {
				r.fail(errors.New("pull returned no image ID"))
				continue
			}
			r.Candidate = v.image
			rec, err := state.Load(dir, r.Key)
			switch {
			case err != nil:
				r.fail(err)
			case r.Candidate.ID == r.Service.Current.ID:
				r.Status = "no_change"
			case !semver.Satisfies(r.Labels["constraint"], r.Candidate.Version):
				r.Status = "constraint_blocked"
			case !r.Update:
				r.Status = "available"
			case rec.Phase == "known_bad" && rec.Candidate == r.Candidate.ID:
				r.Status = "known_bad"
				r.Err = errors.New("previously unhealthy candidate suppressed")
			}
		}
	})
	batches(rows, limit, func(r *Result) string {
		if g := r.Labels["group"]; g != "" {
			return "group:" + g
		}
		return ""
	}, func(batch []*Result) {
		blocked := false
		for _, r := range batch {
			if r.Err != nil || r.Status == "constraint_blocked" || r.Status == "paused" || r.Status == "not_compose_managed" {
				blocked = true
			}
		}
		for _, r := range batch {
			if r.Status != "" {
				continue
			}
			if blocked {
				r.Status = "group_aborted"
				continue
			}
			lock := projects[r.Service.Project]
			lock.Lock()
			if ctx.Err() != nil {
				r.fail(ctx.Err())
			} else {
				apply(ctx, c, o, r)
			}
			lock.Unlock()
			if r.Err != nil {
				blocked = true
			}
		}
	})
	var errs []error
	for i := range rows {
		r := &rows[i]
		if r.Status == "" {
			r.fail(errors.New("missing worker outcome"))
		}
		if r.Err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.Selected[0], r.Err))
		}
	}
	return rows, errors.Join(append(errs, ctx.Err())...)
}
