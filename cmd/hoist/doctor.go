package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/engine"
	"github.com/KingPin/hoist/v2/internal/notify"
	"github.com/KingPin/hoist/v2/internal/state"
)

type Finding struct {
	Check   string         `json:"check"`
	Status  string         `json:"status"`
	Detail  string         `json:"detail"`
	Service *doctorService `json:"service,omitempty"`
}

type doctorService struct {
	Running   int    `json:"running"`
	Replicas  int    `json:"replicas"`
	Health    string `json:"health"`
	Rollback  string `json:"auto_rollback"`
	Preflight string `json:"preflight"`
	Notes     string `json:"notes,omitempty"`
}

const (
	writeSearch     = 2 | 1
	readWriteSearch = 4 | writeSearch
)

// Check the nearest existing parent without creating a directory during --doctor.
func canCreateState(dir string) bool {
	for parent := filepath.Dir(dir); ; parent = filepath.Dir(parent) {
		info, err := os.Stat(parent)
		if !os.IsNotExist(err) || parent == filepath.Dir(parent) {
			return err == nil && info.IsDir() && syscall.Access(parent, writeSearch) == nil
		}
	}
}

func doctor(ctx context.Context, client docker.Client, o config.Options) ([]Finding, error) {
	var findings []Finding
	var result error
	add := func(check, status, detail string) {
		findings = append(findings, Finding{Check: check, Status: status, Detail: detail})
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

	if owner := o["UPDATE_CHECK_UID"]; owner != "" {
		uid := os.Geteuid()
		switch {
		case o["UPDATE_CHECK"] == "off":
			add("self-update", "ok", "automatic Hoist release checks disabled by UPDATE_CHECK=off")
		case o.ChecksReleases(uid):
			add("self-update", "ok", fmt.Sprintf("automatic Hoist release checks enabled for UID %d (%s)", uid, o["UPDATE_CHECK"]))
		default:
			add("self-update", "ok", fmt.Sprintf("automatic Hoist release checks skipped for UID %d, assigned to UID %s", uid, owner))
		}
	}
	if config.True(o["PRUNE_IMAGES"]) {
		add("pruning", "warning", "PRUNE_IMAGES enables daemon-wide pruning")
	}
	if o["KEEP_PREVIOUS_IMAGES"] == "0" {
		add("retention", "warning", "no previous images protected for rollback")
	}
	dir := o["CACHE_LOCATION"]
	if dst := o["MIGRATE_TO"]; dst != "" {
		if canCreateState(dst) {
			add("migration", "warning", "temporary state will migrate to "+dst+" on the next write")
		} else {
			add("migration", "error", "cannot create "+dst)
		}
	} else {
		for _, root := range []string{"/tmp", "/var/tmp", "/private/tmp", os.TempDir()} {
			if strings.HasPrefix(filepath.Clean(dir)+"/", filepath.Clean(root)+"/") {
				add("storage", "warning", "temporary directory in use, set a persistent CACHE_LOCATION to preserve recovery records")
				break
			}
		}
	}
	cacheReady := false
	info, err := os.Lstat(dir)
	switch {
	case os.IsNotExist(err):
		if !canCreateState(dir) {
			add("cache", "error", "cannot create "+dir)
		} else {
			add("cache", "warning", dir+" will be created on first live run")
		}
	case err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || syscall.Access(dir, readWriteSearch) != nil:
		add("cache", "error", dir+" must be accessible, owned by the current user and mode 0700")
	default:
		cacheReady = true
		add("cache", "ok", dir)
		if pending, err := notify.Pending(dir); err != nil {
			add("notifications", "error", err.Error())
		} else if len(pending) > 0 {
			add("notifications", "warning", count(len(pending), "pending notification")+" (see --pending)")
		}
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
	if client.MinFreeSpaceMB > 0 {
		if err := client.CheckSpace(ctx); err != nil {
			add("disk", "error", err.Error())
		} else {
			add("disk", "ok", fmt.Sprintf("at least %d MB available", client.MinFreeSpaceMB))
		}
	}
	services, err := client.Discover(ctx)
	if err != nil {
		add("discovery", "error", err.Error())
		return findings, result
	}
	total, selected, implicitRollback := 0, 0, 0
	for _, s := range services {
		total += len(s.Replicas)
	}
	plan := engine.Plan(services, o, time.Now())
	if d.Compose != "" {
		engine.Readiness(ctx, client, plan, o.Runtime().Parallel)
	}
	for _, p := range plan {
		if !p.Update && !p.Notify {
			continue
		}
		selected++
		target := p.Target()
		if p.Service.Name == "" {
			add(target, "warning", "labelled container has no Compose service")
			continue
		}
		row := doctorService{Replicas: len(p.Service.Replicas), Health: p.Health(), Rollback: "-", Preflight: "skipped"}
		status := "ok"
		var notes []string
		switch {
		case p.Status == engine.LocalBuild:
			row.Preflight = "local build"
			row.Rollback = "-"
		case p.Status == engine.Blocked || p.Err != nil:
			status = "warning"
			row.Preflight = "blocked"
			if p.Err != nil {
				notes = append(notes, p.Err.Error())
			}
		case p.Status != "":
			row.Preflight = human(string(p.Status))
			if !p.HoldUntil.IsZero() {
				notes = append(notes, "temporary hold until "+p.HoldUntil.Format(time.RFC3339))
			}
			if p.Status == engine.GroupAborted {
				status = "warning"
			}
		case d.Compose == "":
			status = "warning"
		default:
			row.Preflight = "passed"
		}
		if cacheReady {
			if _, err := state.ReadHistory(dir, p.Key); err != nil {
				status = "error"
				notes = append(notes, "unreadable deployment history")
			}
		}
		missing := 0
		for _, rep := range p.Service.Replicas {
			if rep.Status == "running" {
				row.Running++
			}
			if rep.Health == "" {
				missing++
			}
			if rep.Status != "running" || rep.Health == "unhealthy" || rep.Health == "starting" {
				notes = append(notes, rep.Name+" "+strings.TrimSpace(rep.Status+" "+rep.Health))
			}
		}
		if missing > 0 {
			if row.Health == "running" {
				row.Health = "no health check"
			}
			if missing != row.Replicas || row.Health != "no health check" {
				row.Health = fmt.Sprintf("%s (%d missing)", row.Health, missing)
			}
		}
		if p.Update && p.Status != engine.LocalBuild {
			rollback := p.Labels["rollback"]
			if rollback == "" {
				rollback = o["ROLLBACK_DEFAULT"]
			}
			row.Rollback = "enabled"
			if !config.True(rollback) {
				row.Rollback = "disabled"
				switch strings.ToLower(rollback) {
				case "":
					implicitRollback++
				case "false", "off", "0", "no":
				default:
					notes = append(notes, "invalid rollback label")
				}
			}
		}
		if status == "ok" && (missing > 0 || len(notes) > 0) {
			status = "warning"
		}
		detail := fmt.Sprintf("Compose preflight %s, %s, automatic rollback %s", row.Preflight, row.Health, row.Rollback)
		if len(notes) > 0 {
			row.Notes = strings.Join(notes, ", ")
			detail += ", " + row.Notes
		}
		add(target, status, detail)
		findings[len(findings)-1].Service = &row
	}
	if implicitRollback > 0 {
		add("rollback", "warning", "automatic rollback defaults to disabled for "+count(implicitRollback, "service"))
	}
	add("discovery", "ok", count(total, "running container")+", "+count(len(services), "discovered service")+", "+count(selected, "selected service"))
	return findings, result
}

func printDoctor(out io.Writer, findings []Finding, quiet bool) error {
	var text strings.Builder
	w := tabwriter.NewWriter(&text, 0, 4, 2, ' ', 0)
	warnings, failures := 0, 0
	for _, f := range findings {
		switch f.Status {
		case "warning":
			warnings++
		case "error":
			failures++
		}
		if f.Service == nil && (!quiet || f.Status != "ok") {
			fmt.Fprintf(w, "%s\t%s\t%s\n", f.Status, clean(f.Check), clean(f.Detail))
		}
	}
	header := false
	for _, f := range findings {
		s := f.Service
		if s == nil || quiet && f.Status == "ok" {
			continue
		}
		if !header {
			fmt.Fprintln(w, "\nSTATUS\tSERVICE\tREPLICAS\tHEALTH\tAUTO-ROLLBACK\tPREFLIGHT")
			header = true
		}
		fmt.Fprintf(w, "%s\t%s\t%d/%d\t%s\t%s\t%s\t%s\n", f.Status, clean(f.Check), s.Running, s.Replicas, clean(s.Health), s.Rollback, s.Preflight, clean(s.Notes))
	}
	fmt.Fprintf(w, "%s · %s\n", count(warnings, "warning"), count(failures, "error"))
	w.Flush()
	_, err := io.WriteString(out, text.String())
	return err
}

func scheduleStatus(ctx context.Context) []Finding {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var findings []Finding
	if runtime.GOOS == "darwin" {
		if exec.CommandContext(ctx, "launchctl", "print", fmt.Sprintf("gui/%d/com.sumguy.hoist", os.Getuid())).Run() == nil {
			findings = append(findings, Finding{Check: "schedule", Status: "ok", Detail: "launchd agent loaded"})
		}
		return findings
	}
	return linuxSchedules(ctx, "/etc/cron.d/hoist")
}

func linuxSchedules(ctx context.Context, cron string) []Finding {
	var findings []Finding
	schedules := 0
	if st, err := os.Lstat(cron); err == nil && st.Mode().IsRegular() {
		data, err := os.ReadFile(cron)
		if err != nil {
			findings = append(findings, Finding{Check: "schedule", Status: "warning", Detail: "cannot read " + cron})
		} else {
			for _, line := range strings.Split(string(data), "\n") {
				f := strings.Fields(line)
				if len(f) == 0 || strings.HasPrefix(f[0], "#") || strings.Contains(f[0], "=") {
					continue
				}
				cmd := 6
				if strings.HasPrefix(f[0], "@") {
					cmd = 2
				}
				if len(f) > cmd && filepath.Base(strings.Trim(f[cmd], "'\"")) == "hoist" {
					schedules++
				}
			}
			if schedules > 0 {
				findings = append(findings, Finding{Check: "schedule", Status: "ok", Detail: cron + " · " + count(schedules, "Hoist job")})
			}
		}
	} else if !os.IsNotExist(err) {
		findings = append(findings, Finding{Check: "schedule", Status: "warning", Detail: "cannot verify " + cron})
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
		if fields["ActiveState"] == "active" {
			schedules++
		}
		status := "ok"
		if fields["ActiveState"] != "active" || fields["UnitFileState"] != "enabled" {
			status = "warning"
		}
		detail := fmt.Sprintf("%s timer %s %s", scope, fields["ActiveState"], fields["UnitFileState"])
		if next := fields["NextElapseUSecRealtime"]; next != "" {
			detail += ", next " + next
		}
		findings = append(findings, Finding{Check: "schedule", Status: status, Detail: detail})
	}
	if schedules > 1 {
		findings = append(findings, Finding{Check: "schedule", Status: "warning", Detail: fmt.Sprintf("%d possible Hoist schedules, check for duplicate runs", schedules)})
	}
	return findings
}
