package engine

import (
	"context"
	"errors"
	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/state"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type fake struct {
	services               []docker.Service
	pulls, deploys, starts atomic.Int32
	unhealthy, failPull    bool
	stopErr                error
}

func (f *fake) Discover(context.Context) ([]docker.Service, error) { return f.services, nil }
func (f *fake) Preflight(context.Context, *docker.Service) error   { return nil }
func (f *fake) Pull(_ context.Context, s docker.Service, _ string) (docker.Image, error) {
	f.pulls.Add(1)
	if f.failPull && s.Name == "b" {
		return docker.Image{}, errors.New("pull")
	}
	return docker.Image{ID: "new", Version: "1.0.0"}, nil
}
func (f *fake) Deploy(ctx context.Context, s docker.Service, img docker.Image) error {
	f.deploys.Add(1)
	return nil
}
func (f *fake) WaitHealthy(ctx context.Context, s docker.Service, d time.Duration, img docker.Image) error {
	if f.unhealthy && f.deploys.Load() == 1 {
		return docker.ErrUnhealthy
	}
	return nil
}
func (f *fake) Stop(context.Context, docker.Service) error {
	return f.stopErr
}
func (f *fake) Start(context.Context, docker.Service) error { f.starts.Add(1); return nil }
func fixture(t *testing.T) (*fake, config.Options) {
	dir := t.TempDir()
	f := &fake{}
	for _, name := range []string{"a", "b"} {
		f.services = append(f.services, docker.Service{Project: name, Name: name, WorkDir: dir, Image: name, Current: docker.Image{ID: "old"}, Replicas: []docker.Container{{Name: name}}, Labels: map[string]string{"com.sumguy.hoist.group": "both", "com.sumguy.hoist.update": "yes", "com.sumguy.hoist.healthcheck.wait": "true"}})
	}
	return f, config.Options{"CACHE_LOCATION": dir, "PARALLEL": "4", "ROLLBACK_DEFAULT": "true", "OPERATION_TIMEOUT": "2", "HEALTHCHECK_TIMEOUT": "2", "HEALTHCHECK_INTERVAL": "1"}
}
func TestGroupPreflight(t *testing.T) {
	f, o := fixture(t)
	f.failPull = true
	r, err := Run(context.Background(), f, o)
	if err == nil || f.deploys.Load() != 0 || r[0].Status != "group_aborted" {
		t.Fatal(r, err)
	}
	f.failPull = false
	f.services[1].Labels["com.sumguy.hoist.constraint"] = ">2"
	r, err = Run(context.Background(), f, o)
	if err != nil || f.deploys.Load() != 0 || r[1].Status != "constraint_blocked" {
		t.Fatal(r, err)
	}
}
func TestApply(t *testing.T) {
	f, o := fixture(t)
	f.unhealthy = true
	r, err := Run(context.Background(), f, o)
	if err == nil || f.deploys.Load() != 2 || r[0].Recovery != "rolled_back" || r[1].Status != "group_aborted" {
		t.Fatal(r, err)
	}
	r, err = Run(context.Background(), f, o)
	if err == nil || f.deploys.Load() != 2 || r[0].Status != "known_bad" {
		t.Fatal(r, err)
	}
}
func TestInterruptedHook(t *testing.T) {
	f, o := fixture(t)
	dir := o["CACHE_LOCATION"]
	hook := filepath.Join(dir, "hook")
	os.WriteFile(hook, []byte("#!/bin/sh\nexit 42\n"), 0700)
	f.services[0].Labels["com.sumguy.hoist.script.update"] = hook
	f.stopErr = docker.ErrDrift
	_, err := Run(context.Background(), f, o)
	if err == nil || f.deploys.Load() != 0 || f.starts.Load() != 0 {
		t.Fatal(err)
	}
	f.stopErr = nil
	_, err = Run(context.Background(), f, o)
	if err == nil || f.deploys.Load() != 0 || f.starts.Load() != 1 {
		t.Fatal(err)
	}
	key := state.Key("a", dir, "a")
	if err := state.Save(dir, key, state.Record{Phase: "hook", Candidate: "new", Previous: "old"}); err != nil {
		t.Fatal(err)
	}
	_, err = Run(context.Background(), f, o)
	if err == nil || f.starts.Load() != 1 || f.deploys.Load() != 0 {
		t.Fatal(err)
	}
}

func TestUnverifiedStopPreservesIntent(t *testing.T) {
	for _, tc := range []struct {
		err      error
		recovery string
	}{
		{context.DeadlineExceeded, "stop_unverified"},
		{errors.New("lost daemon response"), "stop_unverified"},
		{errors.Join(context.Canceled, docker.ErrRestartFailed), "rollback_failed"},
	} {
		f, o := fixture(t)
		f.stopErr = tc.err
		f.services[0].Labels["com.sumguy.hoist.script.update"] = "/bin/sh -c true"
		rows, err := Run(context.Background(), f, o)
		if !errors.Is(err, tc.err) || rows[0].Recovery != tc.recovery || rows[1].Status != GroupAborted {
			t.Fatal(rows, err)
		}
		f.services = f.services[1:]
		f.stopErr = nil
		if _, err = Run(context.Background(), f, o); err == nil || f.deploys.Load() != 0 || f.pulls.Load() != 2 {
			t.Fatal("absent service with uncertain stop did not block the next run", err)
		}
	}
}

func TestKilledHookAndStoppedService(t *testing.T) {
	f, o := fixture(t)
	hook := filepath.Join(o["CACHE_LOCATION"], "hook")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nkill -KILL $$\n"), 0700); err != nil {
		t.Fatal(err)
	}
	f.services[0].Labels["com.sumguy.hoist.script.update"] = hook
	if _, err := Run(context.Background(), f, o); err == nil {
		t.Fatal("expected hook failure")
	}
	if _, err := Run(context.Background(), f, o); err == nil || f.starts.Load() != 1 {
		t.Error("repeated interrupted hook", err)
	}
	f.services = f.services[1:]
	if _, err := Run(context.Background(), f, o); err == nil || f.deploys.Load() != 0 {
		t.Error("missing stopped service did not block update", err)
	}
}

type badRecovery struct{ *fake }

func (f badRecovery) WaitHealthy(_ context.Context, _ docker.Service, _ time.Duration, img docker.Image) error {
	if img.ID == "new" {
		return docker.ErrUnhealthy
	}
	return errors.New("unhealthy old replica")
}

func TestRollbackFailure(t *testing.T) {
	f, o := fixture(t)
	rows, err := Run(context.Background(), badRecovery{f}, o)
	if err == nil || rows[0].Recovery != "rollback_failed" || rows[1].Status != "group_aborted" {
		t.Fatal(rows, err)
	}
	if _, err = Run(context.Background(), f, o); err == nil || f.deploys.Load() != 2 {
		t.Fatal("unverified recovery was ignored")
	}
}

func TestDiscoveryBeforeFiltering(t *testing.T) {
	f, o := fixture(t)
	o["ONLY"] = "b"
	f.failPull = true
	var found Progress
	rows, err := Run(context.Background(), f, o, func(p Progress) {
		if p.Stage == "discovered" {
			found = p
		}
	})
	if err == nil || found.Services != 2 || found.Replicas != 2 || len(rows) != 1 || !rows[0].Checked {
		t.Fatal(found, rows, err)
	}
}

func TestUnattendedLimits(t *testing.T) {
	for _, tc := range []struct {
		group, fail bool
		want        Outcome
		deployments int32
	}{
		{true, false, "update_limit", 0},
		{false, false, "update_limit", 1},
		{false, true, "circuit_open", 2}, // failed deployment and rollback
	} {
		f, o := fixture(t)
		if !tc.group {
			for _, s := range f.services {
				delete(s.Labels, "com.sumguy.hoist.group")
			}
		}
		if tc.fail {
			f.unhealthy = true
			o["MAX_CONSECUTIVE_FAILURES"] = "1"
		} else {
			o["MAX_UPDATES_PER_RUN"] = "1"
		}
		rows, err := Run(context.Background(), f, o)
		if (err != nil) != tc.fail || f.deploys.Load() != tc.deployments || (rows[0].Status != tc.want && rows[1].Status != tc.want) || tc.group && rows[0].Status != rows[1].Status {
			t.Fatalf("%+v: %s %s deploys=%d err=%v", tc, rows[0].Status, rows[1].Status, f.deploys.Load(), err)
		}
	}
}

type intermittentDeploy struct{ *fake }

func (f intermittentDeploy) Deploy(context.Context, docker.Service, docker.Image) error {
	if f.deploys.Add(1) == 2 {
		return nil
	}
	return errors.New("deploy failed")
}

func TestCircuitResetsOnSuccess(t *testing.T) {
	f, o := fixture(t)
	o["ROLLBACK_DEFAULT"] = "false"
	o["MAX_CONSECUTIVE_FAILURES"] = "2"
	f.services = nil
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		f.services = append(f.services, docker.Service{Project: name, Name: name, WorkDir: o["CACHE_LOCATION"], Image: name, Current: docker.Image{ID: "old"}, Replicas: []docker.Container{{Name: name}}, Labels: map[string]string{"com.sumguy.hoist.update": "true"}})
	}
	rows, err := Run(context.Background(), intermittentDeploy{f}, o)
	counts := map[Outcome]int{}
	for _, r := range rows {
		counts[r.Status]++
	}
	if err == nil || f.deploys.Load() != 4 || counts[Updated] != 1 || counts[UpdateFailed] != 3 || counts[CircuitOpen] != 1 {
		t.Fatal(counts, err)
	}
}

func TestTemporaryHold(t *testing.T) {
	f, o := fixture(t)
	now := time.Now()
	o["HOLD"] = "b"
	o["FOR"] = "1h"
	if _, err := SetHold(f.services, o, now); err != nil {
		t.Fatal(err)
	}
	delete(o, "HOLD")
	delete(o, "FOR")
	rows, err := Run(context.Background(), f, o)
	if err != nil || rows[1].Status != Paused || f.deploys.Load() != 0 || f.pulls.Load() != 1 {
		t.Fatal(rows, err)
	}
	if Plan(f.services, o, now.Add(time.Hour))[1].Status != "" {
		t.Fatal("expired hold")
	}
	o["UNHOLD"] = "b"
	if _, err := SetHold(append(f.services, f.services[1]), o, now); err == nil {
		t.Fatal("ambiguous target")
	}
	o["UNHOLD"] = "b/b"
	if _, err := SetHold(f.services, o, now); err != nil {
		t.Fatal(err)
	}
	if Plan(f.services, o, now)[1].Status != "" {
		t.Fatal("still held")
	}
	if err := os.WriteFile(filepath.Join(o["CACHE_LOCATION"], "holds.json"), []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	if Plan(f.services, o, now)[1].Status != Blocked {
		t.Fatal("unreadable holds must block deployment")
	}
}
