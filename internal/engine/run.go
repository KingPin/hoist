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

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/notify"
	"github.com/KingPin/hoist/v2/internal/semver"
	"github.com/KingPin/hoist/v2/internal/state"
)

type client interface {
	Stable(context.Context, docker.Service, time.Duration, docker.Image, time.Duration) error
	Local(context.Context, string) (docker.Image, error)
	Keep(context.Context, docker.Image, string) error
	Forget(context.Context, docker.Image, string) error
	Discover(context.Context) ([]docker.Service, error)
	Preflight(context.Context, *docker.Service) error
	Pull(context.Context, docker.Service, string) (docker.Image, error)
	Deploy(context.Context, docker.Service, docker.Image) error
	WaitHealthy(context.Context, docker.Service, time.Duration, docker.Image) error
	Stop(context.Context, docker.Service) error
	Start(context.Context, docker.Service) error
}

type Result struct {
	suppressed state.Record
	progress   func(Progress)
	PlanEntry
	Recovery, VerifiedHealth string
	Duration                 time.Duration
	Checked                  bool // Includes shared and failed registry lookups or pulls.
	history                  state.History
	loaded                   bool
}

func (r Result) Event() notify.Event {
	s := r.Service
	e := notify.Event{Key: r.Key, Labels: r.Labels, Container: r.Selected[0], Image: s.Image, Service: s.Name, WorkDir: s.WorkDir,
		OldID: s.Current.ID, OldVersion: s.Current.Version, OldRevision: s.Current.Revision,
		NewID: r.Candidate.ID, NewVersion: r.Candidate.Version, NewRevision: r.Candidate.Revision}
	e.Failure = r.notificationReason()
	e.Project = s.Project
	e.Replicas = len(s.Replicas)
	e.Duration = r.Duration
	e.Health = r.VerifiedHealth
	if e.Health == "" {
		e.Health = r.Health()
	}
	e.Recovery = r.Recovery
	e.Source = r.Candidate.Source
	e.RollbackAvailable = r.Status == Updated && len(r.history.Retained) > 0 && r.history.Retained[0].ID == s.Current.ID
	if !r.Notify {
		return e
	}
	switch r.Status {
	case NoChange:
		if e.Health == "healthy" || e.Health == "running" {
			e.Status = "no_change"
		}
	case ManualRollback:
		e.Status = "manual_rollback"
	case Updated:
		e.Status = "update_success"
	case Blocked, ConstraintBlocked:
		e.Status = "update_blocked"
	case GroupAborted:
		e.Status = "update_aborted"
	case Available:
		e.Status = "update_available"
	case Unhealthy, UpdateFailed, KnownBad:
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

func validate(r *Result, rollback bool) error {
	if v := r.Labels["healthcheck.timeout"]; v != "" {
		n, err := strconv.ParseUint(v, 10, 31)
		if err != nil || n == 0 {
			return errors.New("invalid healthcheck.timeout")
		}
	}
	if cmd := r.Labels["script.update"]; cmd != "" && r.Update && !rollback {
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

func Run(ctx context.Context, c client, o config.Options, observers ...func(Progress)) ([]Result, error) {
	services, err := c.Discover(ctx)
	if err != nil {
		return nil, err
	}
	plan := Plan(services, o, time.Now())
	cfg := o.Runtime()
	if cfg.Mode == "rollback" || cfg.Mode == "retry" {
		plan, err = manual(plan, cfg)
		if err != nil {
			return nil, err
		}
	}
	rows := make([]Result, len(plan))
	projects := map[string]*sync.Mutex{}
	if len(observers) > 0 {
		n := 0
		for _, s := range services {
			n += len(s.Replicas)
		}
		observers[0](Progress{Stage: "discovered", Services: len(services), Replicas: n})
	}
	for i, p := range plan {
		if len(observers) > 0 {
			rows[i].progress = observers[0]
		}
		rows[i].PlanEntry = p
		projects[p.Service.Project] = new(sync.Mutex)
	}
	limit := cfg.Parallel
	records, err := state.Pending(o["CACHE_LOCATION"])
	if err != nil {
		return nil, err
	}
	batches(rows, limit, func(r *Result) string { return r.Service.Project }, func(batch []*Result) {
		preflight := batchPreflight(c)
		for _, r := range batch {
			if r.Status != "" {
				continue
			}
			h, err := state.ReadHistory(cfg.Cache, r.Key)
			if err != nil {
				r.fail(err)
				continue
			}
			r.history = h
			r.loaded = true
			r.suppressed = records[r.Key]
			r.preflight(ctx, preflight, cfg.Mode)
		}
	})
	var budget sync.Mutex
	remaining, failures := cfg.MaxUpdates, 0
	// Different credentials for one tag must not race its pull and inspect.
	pipeline(rows, cfg, func(batch []*Result) {
		type pull struct {
			image docker.Image
			err   error
		}
		cache := map[[2]string]pull{}
		for _, r := range batch {
			if r.Status != "" {
				continue
			}
			if cfg.Mode == "rollback" {
				if err := r.previous(ctx, c); err != nil {
					r.fail(err)
				}
				continue
			}
			r.Checked = true
			auth := r.Labels["registry.authfile"]
			key := [2]string{r.Service.PullKey(), auth}
			v, ok := cache[key]
			if !ok || key[0] == "" {
				done := r.begin("pull")
				v.image, v.err = c.Pull(ctx, r.Service, auth)
				done()
				cache[key] = v
			}
			if errors.Is(v.err, docker.ErrDiskSpace) {
				r.Checked = false
				r.block(v.err)
				continue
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
			rec := r.suppressed
			switch {
			case r.Candidate.ID == r.Service.Current.ID:
				r.Status = NoChange
			case !semver.Satisfies(r.Labels["constraint"], r.Candidate.Version):
				r.Status = ConstraintBlocked
			case !r.Update:
				r.Status = Available
			case cfg.Mode == "retry" && r.Target() == cfg.Target:
				if rec.Phase != "known_bad" || rec.Candidate != r.Candidate.ID {
					r.fail(errors.New("retry requires a matching suppressed candidate"))
				} else if err := r.hold(cfg, time.Now()); err != nil {
					r.fail(err)
				}
			case rec.Phase == "known_bad" && rec.Candidate == r.Candidate.ID:
				r.Status = KnownBad
				r.Err = errors.New("previously unhealthy candidate suppressed")
			default:
				if err := r.hold(cfg, time.Now()); err != nil {
					r.fail(err)
				}
			}
		}
	}, func(batch []*Result) {
		blocked := false
		needed := 0
		for _, r := range batch {
			if r.Status == "" {
				needed++
			}
			if r.Err != nil || r.Status.blocksGroup() {
				blocked = true
			}
		}
		// Reserve the entire group before starting any member.
		limited := false
		if !blocked && cfg.MaxUpdates > 0 {
			budget.Lock()
			limited = needed > remaining
			if !limited {
				remaining -= needed
			}
			budget.Unlock()
		}
		for _, r := range batch {
			if r.Status != "" {
				continue
			}
			if cfg.Mode == "retry" && r.Target() != cfg.Target {
				r.Status = PeerChecked
				continue
			}
			if blocked {
				r.Status = GroupAborted
				continue
			}
			if cfg.MaxFailures > 0 && failures >= cfg.MaxFailures {
				r.Status = CircuitOpen
				continue
			}
			if limited {
				r.Status = UpdateLimit
				continue
			}
			lock := projects[r.Service.Project]
			lock.Lock()
			if ctx.Err() != nil {
				r.fail(ctx.Err())
			} else {
				if err := r.retention(ctx, c, cfg, true); err != nil {
					r.fail(err)
				} else {
					apply(ctx, c, o, r)
				}
			}
			lock.Unlock()
			if cfg.MaxFailures > 0 {
				if r.Err != nil {
					failures++
				} else {
					failures = 0
				}
			}
			if r.Err != nil {
				blocked = true
			}
		}
		// Commit each group's attempts before waiting for unrelated downloads.
		for _, r := range batch {
			if !r.loaded {
				continue
			}
			switch r.Status {
			case Blocked, UpdateFailed, Unhealthy, Updated, ManualRollback:
				r.Err = errors.Join(r.Err, r.record(cfg.Cache))
			}
		}
	})
	var errs []error
	for i := range rows {
		r := &rows[i]
		if r.Status == "" {
			r.fail(errors.New("missing worker outcome"))
		}
		if r.loaded && r.Status != LocalBuild {
			if r.Err == nil {
				r.Err = r.retention(ctx, c, cfg, false)
			}
		}
		if r.Err != nil {
			errs = append(errs, ServiceError{Target: r.Target(), Err: r.Err})
		}
	}
	if cfg.Mode == "retry" && rows[0].Status != Updated {
		errs = append(errs, fmt.Errorf("retry did not deploy: %s", rows[0].Status))
	}
	return rows, errors.Join(append(errs, ctx.Err())...)
}
