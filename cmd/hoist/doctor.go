package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/KingPin/hoist/internal/config"
	"github.com/KingPin/hoist/internal/docker"
	"github.com/KingPin/hoist/internal/engine"
	"github.com/KingPin/hoist/internal/state"
)

type Finding struct {
	Check  string `json:"check"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

const (
	writeSearch     = 2 | 1
	readWriteSearch = 4 | writeSearch
)

func doctor(ctx context.Context, client docker.Client, o config.Options) ([]Finding, error) {
	var findings []Finding
	var result error
	add := func(check, status, detail string) {
		findings = append(findings, Finding{check, status, detail})
		if status == "error" {
			result = errors.New("doctor detected errors")
		}
	}
	if path := o["CONFIG"]; path != "" {
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			add("configuration", "error", "configuration file unavailable")
		} else if st.Mode().Perm()&0077 != 0 {
			add("configuration", "warning", path+" should have mode 0600")
		} else {
			add("configuration", "ok", path)
		}
	} else {
		add("configuration", "ok", "using defaults and overrides")
	}

	dir := o["CACHE_LOCATION"]
	info, err := os.Lstat(dir)
	switch {
	case os.IsNotExist(err):
		parent := filepath.Dir(dir)
		for parent != "/" {
			if _, e := os.Stat(parent); !os.IsNotExist(e) {
				break
			}
			parent = filepath.Dir(parent)
		}
		if syscall.Access(parent, writeSearch) != nil {
			add("cache", "error", "cannot create "+dir)
		} else {
			add("cache", "warning", dir+" will be created on first live run")
		}
	case err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || syscall.Access(dir, readWriteSearch) != nil:
		add("cache", "error", dir+" must be accessible, owned by the current user and mode 0700")
	default:
		add("cache", "ok", dir)
		pending, err := state.Pending(dir)
		switch {
		case err != nil:
			add("recovery", "error", err.Error())
		case len(pending) > 0:
			add("recovery", "warning", fmt.Sprintf("%d suppressed images", len(pending)))
		default:
			add("recovery", "ok", "no interrupted deployments")
		}
	}

	d, err := client.Doctor(ctx)
	if err != nil {
		add("docker", "error", err.Error())
	}
	if d.Context != "" {
		add("context", "ok", d.Context)
	}
	if d.Compose != "" {
		add("compose", "ok", d.Compose)
	}
	if details := scheduleStatus(ctx); len(details) != 0 {
		findings = append(findings, details...)
	} else {
		add("schedule", "warning", "no managed schedule detected")
	}
	if d.Version == "" {
		return findings, result
	}
	add("daemon", "ok", d.Version+" "+d.Platform)
	services, err := client.Discover(ctx)
	if err != nil {
		add("discovery", "error", err.Error())
		return findings, result
	}
	total, managed := 0, 0
	for _, s := range services {
		total += len(s.Replicas)
	}
	for _, p := range engine.Plan(services, o, time.Now()) {
		if !p.Update && !p.Notify {
			continue
		}
		target := p.Target()
		if p.Service.Name == "" {
			add(target, "warning", "labelled container has no Compose service")
			continue
		}
		managed++
		switch {
		case p.Err != nil:
			add(target, "error", p.Err.Error())
		case d.Compose != "":
			if err := client.Preflight(ctx, &p.Service); err != nil {
				add(target, "warning", err.Error())
			} else {
				add(target, "ok", "Compose preflight passed")
			}
		}
		for _, rep := range p.Service.Replicas {
			switch {
			case rep.Status != "running" || rep.Health == "unhealthy":
				add(target, "warning", rep.Name+" unhealthy or stopped")
			case rep.Health == "":
				add(target, "warning", rep.Name+" has no health check")
			case rep.Health == "starting":
				add(target, "warning", rep.Name+" starting")
			}
		}
		rollback := p.Labels["rollback"]
		if rollback == "" {
			rollback = o["ROLLBACK_DEFAULT"]
		}
		if p.Update && !config.True(rollback) {
			add(target, "warning", "automatic rollback disabled")
		}
	}
	add("discovery", "ok", fmt.Sprintf("%d running containers, %d selected services", total, managed))
	return findings, result
}

func scheduleStatus(ctx context.Context) []Finding {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var findings []Finding
	if runtime.GOOS == "darwin" {
		if exec.CommandContext(ctx, "launchctl", "print", fmt.Sprintf("gui/%d/com.sumguy.hoist", os.Getuid())).Run() == nil {
			findings = append(findings, Finding{"schedule", "ok", "launchd agent loaded"})
		}
		return findings
	}
	if st, err := os.Stat("/etc/cron.d/hoist"); err == nil && st.Mode().IsRegular() {
		findings = append(findings, Finding{"schedule", "ok", "/etc/cron.d/hoist present"})
	}
	for _, scope := range []string{"system", "user"} {
		out, err := exec.CommandContext(ctx, "systemctl", "--"+scope, "show", "hoist.timer", "--property=LoadState,ActiveState,UnitFileState,NextElapseUSecRealtime").Output()
		if err != nil {
			continue
		}
		fields := map[string]string{}
		for _, line := range strings.Split(string(out), "\n") {
			key, value, _ := strings.Cut(line, "=")
			fields[key] = value
		}
		if fields["LoadState"] == "not-found" || fields["ActiveState"] == "" {
			continue
		}
		status := "ok"
		if fields["ActiveState"] != "active" || fields["UnitFileState"] != "enabled" {
			status = "warning"
		}
		detail := fmt.Sprintf("%s timer %s %s", scope, fields["ActiveState"], fields["UnitFileState"])
		if next := fields["NextElapseUSecRealtime"]; next != "" {
			detail += ", next " + next
		}
		findings = append(findings, Finding{"schedule", status, detail})
	}
	return findings
}
