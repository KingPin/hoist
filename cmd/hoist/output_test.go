package main

import (
	"encoding/json"
	"github.com/KingPin/hoist/internal/config"
	"github.com/KingPin/hoist/internal/docker"
	"github.com/KingPin/hoist/internal/engine"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReport(t *testing.T) {
	s := docker.Service{Project: "demo", Name: "app", Labels: map[string]string{"token": "secret"}, Replicas: []docker.Container{{Name: "first"}, {Name: "second"}}}
	p := engine.PlanEntry{Service: s, Selected: []string{"first", "second"}, Status: "no_change"}
	line := describe(engine.Result{PlanEntry: p}, false)
	b, _ := json.Marshal(line)
	if strings.Contains(string(b), "secret") || line.Replicas != 2 || line.Status != "no_change" {
		t.Fatal(string(b))
	}
	path := filepath.Join(t.TempDir(), "metrics.prom")
	if err := metrics(path, []serviceView{line}, true, 1); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "hoist_containers_discovered 2\n") {
		t.Fatal(string(data))
	}
}

func TestPreviewReportsIncompleteSelection(t *testing.T) {
	p := engine.PlanEntry{Selected: []string{"one"}, Status: "update_failed", Err: os.ErrInvalid}
	u := output{cfg: config.Runtime{Mode: "list"}}
	if err := u.report([]serviceView{describe(engine.Result{PlanEntry: p}, true)}, 0, p.Err); err == nil {
		t.Fatal("ambiguous service omitted from errors")
	}
}
