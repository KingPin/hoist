package main

import (
	"bytes"
	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/engine"
	"strings"
	"testing"
	"time"
)

func TestLongElapsed(t *testing.T) {
	for d, want := range map[time.Duration]string{
		59 * time.Second:          "59.00s",
		time.Minute:               "1m 0s",
		175 * time.Second:         "2m 55s",
		119900 * time.Millisecond: "2m 0s",
	} {
		if got := elapsed(d); got != want {
			t.Errorf("%s: got %s, want %s", d, got, want)
		}
	}
}

func TestActiveMethodAndSlowestOperations(t *testing.T) {
	u := output{cfg: config.Runtime{Mode: "check", Verbose: true}}
	for _, target := range []string{"old", "fast", "slow", "last"} {
		u.activity(engine.Progress{Stage: "check", Target: target, Image: "secret"})
	}
	u.checkMethod("old", "GHCR HTTPS · anonymous")
	u.checkMethod("old", "Docker CLI · direct lookup failed")
	u.activity(engine.Progress{Stage: "check", Target: "fast", Elapsed: time.Second})
	if got := u.phaseSummary(false); !strings.Contains(got, "Waiting for old · Docker CLI · ") || strings.Contains(got, "secret") {
		t.Fatal(got)
	}
	for i, target := range []string{"old", "last", "slow"} {
		u.activity(engine.Progress{Stage: "check", Target: target, Elapsed: time.Duration(i+2) * time.Second})
	}
	if len(u.running) != 0 || len(u.slowest) != 3 || u.slowest[0].target != "slow" || u.slowest[2].method != "Docker CLI" || strings.Contains(u.phaseSummary(false), "Waiting") {
		t.Fatal(u.slowest, u.running)
	}
}

func TestInteractiveWait(t *testing.T) {
	var b bytes.Buffer
	u := output{cfg: config.Runtime{Mode: "check"}, start: time.Now(), terminal: &b}
	u.activity(engine.Progress{Stage: "check", Target: "a/web"})
	u.running[0].start = time.Now().Add(-time.Minute)
	u.checkMethod("a/web", "Docker CLI")
	u.draw()
	if !strings.Contains(b.String(), "Waiting for a/web · Docker CLI · 1m ") {
		t.Fatal(b.String())
	}
}
