package engine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/state"
)

func apply(ctx context.Context, c client, o config.Options, r *Result) {
	s := r.Service
	cfg := o.Runtime()
	manual := cfg.Mode == "rollback"
	dir := cfg.Cache
	record := state.Record{Previous: s.Current.ID, Candidate: r.Candidate.ID}
	mark := func(phase string) error {
		record.Phase = phase
		return state.Save(dir, r.Key, record)
	}
	restore := func() error {
		if r.suppressed.Phase != "" {
			return state.Save(dir, r.Key, r.suppressed)
		}
		return mark("")
	}
	timeout := cfg.HealthTimeout
	if v := r.Labels["healthcheck.timeout"]; v != "" {
		n, _ := strconv.Atoi(v)
		timeout = time.Duration(n) * time.Second
	}
	wait := func(ctx context.Context, img docker.Image) error {
		done := r.begin("health")
		defer done()
		ctx, cancel := context.WithTimeout(ctx, timeout+r.policy.stable)
		defer cancel()
		if r.policy.stable > 0 {
			return c.Stable(ctx, s, cfg.Interval, img, r.policy.stable)
		}
		return c.WaitHealthy(ctx, s, cfg.Interval, img)
	}
	hook := strings.Fields(r.Labels["script.update"])
	if manual {
		hook = nil
	}
	abort := func(cause error, restart bool) {
		r.fail(cause)
		if restart {
			if err := c.Start(context.WithoutCancel(ctx), s); err != nil {
				r.Recovery = "rollback_failed"
				r.Err = errors.Join(r.Err, err)
				return
			}
		}
		r.Err = errors.Join(r.Err, restore())
	}
	if len(hook) > 0 {
		if err := mark("hook"); err != nil {
			r.fail(err)
			return
		}
		done := r.begin("stop")
		stopErr := c.Stop(ctx, s)
		done()
		if err := stopErr; err != nil {
			if errors.Is(err, docker.ErrDrift) {
				abort(err, false)
				return
			}
			// Docker may have stopped the attempted replica even if the CLI failed.
			r.fail(err)
			r.Recovery = "stop_unverified"
			if errors.Is(err, docker.ErrRestartFailed) {
				r.Recovery = "rollback_failed"
			}
			return
		}
		hookCtx, cancel := context.WithTimeout(ctx, o.Seconds("OPERATION_TIMEOUT"))
		done = r.begin("hook")
		_, err := docker.Run(hookCtx, "", r.Event().Env(), hook...)
		done()
		var exit *exec.ExitError
		interrupted := hookCtx.Err() != nil || (errors.As(err, &exit) && exit.ExitCode() == -1)
		cancel()
		if err != nil {
			if interrupted {
				r.fail(errors.Join(err, c.Start(context.WithoutCancel(ctx), s)))
				return // A killed migration may already have changed data. Keep the intent.
			}
			abort(fmt.Errorf("update hook: %w", err), true)
			return
		}
	}
	if err := mark("deploy"); err != nil {
		r.fail(err)
		if len(hook) > 0 {
			r.Err = errors.Join(err, c.Start(context.WithoutCancel(ctx), s))
		}
		return
	}
	done := r.begin("deploy")
	err := c.Deploy(ctx, s, r.Candidate)
	done()
	if errors.Is(err, docker.ErrDrift) {
		abort(err, len(hook) > 0)
		return
	}
	if err == nil {
		r.VerifiedHealth = "running"
	}
	if err == nil && (manual || r.policy.stable > 0 || config.True(r.Labels["healthcheck.wait"])) {
		err = wait(ctx, r.Candidate)
		if err == nil {
			r.VerifiedHealth = "verified"
		} else {
			r.VerifiedHealth = "failed"
		}
	}
	if err == nil {
		if manual {
			r.Status = ManualRollback
			record.Candidate = s.Current.ID
			record.Previous = r.Candidate.ID
			if err = mark("known_bad"); err != nil {
				r.fail(err)
			}
			return
		}
		r.Status = Updated
		if err = mark(""); err != nil {
			r.fail(err)
		}
		return
	}
	r.fail(err)
	unhealthy := errors.Is(err, docker.ErrUnhealthy)
	if unhealthy {
		r.Status = Unhealthy
	}
	rollback := r.Labels["rollback"]
	if rollback == "" {
		rollback = o["ROLLBACK_DEFAULT"]
	}
	if (!manual && !config.True(rollback)) || ctx.Err() != nil || errors.Is(err, docker.ErrDrift) {
		return
	}
	if err = mark("rollback"); err == nil {
		done = r.begin("rollback")
		err = c.Deploy(ctx, s, s.Current)
		done()
		if err == nil {
			err = wait(ctx, s.Current)
		}
	}
	if err != nil {
		r.Recovery = "rollback_failed"
		r.Err = errors.Join(r.Err, fmt.Errorf("rollback: %w", err))
		return
	}
	r.Recovery = "rolled_back"
	if unhealthy {
		r.Err = errors.Join(r.Err, mark("known_bad"))
	} else {
		r.Err = errors.Join(r.Err, restore())
	}
}
