package main

import (
	"bytes"
	"encoding/json"
	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/engine"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReport(t *testing.T) {
	s := docker.Service{Project: "demo", Name: "app", Labels: map[string]string{"token": "secret"}, Replicas: []docker.Container{{Name: "first"}, {Name: "second"}}}
	p := engine.PlanEntry{Service: s, Selected: []string{"first", "second"}, Status: "no_change"}
	line := describe(engine.Result{PlanEntry: p}, false, nil)
	b, _ := json.Marshal(line)
	if strings.Contains(string(b), "secret") || line.Replicas != 2 || line.Status != "no_change" {
		t.Fatal(string(b))
	}
	path := filepath.Join(t.TempDir(), "metrics.prom")
	u := output{containers: 3, discovered: 2}
	if err := u.metrics(path, []serviceView{line}, true, 1); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "hoist_containers_discovered 3\n") || !strings.Contains(string(data), "hoist_services_checked 0\n") {
		t.Fatal(string(data))
	}
}

func TestPreviewReportsIncompleteSelection(t *testing.T) {
	p := engine.PlanEntry{Selected: []string{"one"}, Status: "update_failed", Err: os.ErrInvalid}
	u := output{cfg: config.Runtime{Mode: "list"}}
	if err := u.report([]serviceView{describe(engine.Result{PlanEntry: p}, true, nil)}, 0, p.Err); err == nil {
		t.Fatal("ambiguous service omitted from errors")
	}
}

func TestInteractiveProgress(t *testing.T) {
	var b bytes.Buffer
	u := output{terminal: &b, start: time.Now(), cfg: config.Runtime{Mode: "check"}}
	for _, d := range []time.Duration{0, 0, time.Second, time.Second} {
		u.progress(engine.Progress{Stage: "check", Elapsed: d})
	}
	if !strings.Contains(b.String(), "Checking registry · 2 operations active") || !strings.HasSuffix(b.String(), "\r\033[K") {
		t.Fatal(b.String())
	}
	for _, mode := range []config.Runtime{{JSON: true}, {Quiet: true}} {
		b.Reset()
		u.cfg = mode
		u.progress(engine.Progress{Stage: "check"})
		if b.Len() != 0 {
			t.Fatal("progress leaked")
		}
	}
	if elapsed(2462*time.Millisecond) != "2.46s" || elapsed(time.Millisecond) != "1ms" {
		t.Fatal("duration precision")
	}
}

func TestDescribeChannels(t *testing.T) {
	p := engine.PlanEntry{Selected: []string{"one"}, Notify: true, Labels: map[string]string{"generic.webhook": "private"}}
	cfg := config.Options{"GLOBAL_SLACK_WEBHOOK": "secret"}
	v := describe(engine.Result{PlanEntry: p}, true, cfg)
	b, _ := json.Marshal(v)
	if strings.Join(v.Channels, ",") != "generic,slack" || strings.Contains(string(b), "private") || strings.Contains(string(b), "secret") {
		t.Fatal(string(b))
	}
	p.Notify = false
	if len(describe(engine.Result{PlanEntry: p}, true, cfg).Channels) != 0 {
		t.Fatal("notifications disabled")
	}
}

func TestOverlappingPhases(t *testing.T) {
	u := output{start: time.Now(), cfg: config.Runtime{Mode: "live"}}
	stop := u.monitor()
	for _, e := range []engine.Progress{{Stage: "pull"}, {Stage: "pull"}, {Stage: "deploy"}, {Stage: "pull", Elapsed: 1}} {
		u.activity(e)
	}
	if got := u.phaseSummary(false); got != "pull 1 done/1 active · deploy 0 done/1 active" {
		t.Fatal(got)
	}
	u.activity(engine.Progress{Stage: "pull", Elapsed: 1})
	u.activity(engine.Progress{Stage: "deploy", Elapsed: 1})
	stop()
	if u.active != 0 || u.phases["pull"].done != 2 || !strings.Contains(u.phaseSummary(true), "deploy ") {
		t.Fatal(u.phases)
	}
}

func TestRedirectedErrors(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	prev := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = prev }()
	u := output{cfg: config.Runtime{Mode: "dry-run"}, color: true, errorColor: isTerminal(f)}
	u.report([]serviceView{{Service: "web", Status: engine.Blocked, Reason: "drift"}, {Service: "worker", Status: engine.OutsideWindow, Reason: "outside the maintenance window"}}, 0, nil)
	b, err := os.ReadFile(f.Name())
	if err != nil || !bytes.Contains(b, []byte("drift")) || bytes.ContainsAny(b, "\033") || bytes.Contains(b, []byte("worker")) {
		t.Fatal(string(b), err)
	}
}
