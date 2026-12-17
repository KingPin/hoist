package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/engine"
	"github.com/KingPin/hoist/v2/internal/notify"
)

type serviceView struct {
	Checked    bool           `json:"checked"`
	Service    string         `json:"service"`
	Project    string         `json:"project"`
	Image      string         `json:"image"`
	Version    string         `json:"version,omitempty"`
	Current    string         `json:"image_id,omitempty"`
	Candidate  string         `json:"candidate_id,omitempty"`
	Replicas   int            `json:"replicas"`
	Running    int            `json:"running"`
	Health     string         `json:"health"`
	Update     bool           `json:"update"`
	Notify     bool           `json:"notify"`
	Status     engine.Outcome `json:"status"`
	Reason     string         `json:"reason,omitempty"`
	Recovery   string         `json:"recovery,omitempty"`
	Duration   int64          `json:"duration_ms"`
	Containers []string       `json:"containers,omitempty"`
	Files      []string       `json:"compose_files,omitempty"`
	Policy     []string       `json:"policy,omitempty"`
	Channels   []string       `json:"notification_channels,omitempty"`
	Routes     []string       `json:"notification_labels,omitempty"`
	Cached     string         `json:"last_notified_id,omitempty"`
}

func describe(r engine.Result, verbose bool, opts config.Options) serviceView {
	s := r.Service
	v := serviceView{Checked: r.Checked, Project: s.Project, Service: s.Name, Image: s.Image, Current: s.Current.ID, Version: s.Current.Version, Candidate: r.Candidate.ID, Replicas: len(s.Replicas), Health: r.Health(), Update: r.Update, Notify: r.Notify, Status: r.Status, Recovery: r.Recovery, Duration: r.Duration.Round(time.Millisecond).Milliseconds()}
	if v.Service == "" {
		v.Service = r.Selected[0]
	}
	if r.VerifiedHealth != "" {
		v.Health = r.VerifiedHealth
	}
	for _, c := range s.Replicas {
		if c.Status == "running" {
			v.Running++
		}
	}
	if !r.HoldUntil.IsZero() {
		v.Reason = "Temporary hold until " + r.HoldUntil.Format(time.RFC3339)
	}
	if r.Err != nil {
		v.Reason = r.Err.Error()
	}
	for _, key := range strings.Fields("group constraint pause_until min_age cooldown healthcheck.wait healthcheck.stabilize rollback strategy") {
		if x := r.Labels[key]; x != "" {
			v.Policy = append(v.Policy, key+"="+x)
		}
	}
	if verbose {
		v.Files = s.Files
		if r.Notify {
			v.Channels = notify.Channels(opts, r.Labels)
		}
		for _, rep := range s.Replicas {
			v.Containers = append(v.Containers, fmt.Sprintf("%s %s %s %s", rep.Name, rep.ID, rep.Status, rep.Health))
		}
		for _, k := range strings.Fields("discord.webhook generic.webhook slack.webhook telegram.bot_token gotify.url ntfy.url teams.webhook matrix.homeserver script.notify") {
			if r.Labels[k] != "" {
				v.Routes = append(v.Routes, k)
			}
		}
	}
	return v
}

type output struct {
	notifications          *notify.Report
	warnings               []string
	cfg                    config.Runtime
	start                  time.Time
	file                   *slog.Logger
	color, errorColor      bool
	mu                     sync.Mutex
	terminal               io.Writer
	active                 int
	discovered, containers int
	running, slowest       []operation
	phases                 map[string]*phase
}

func (u *output) log(level slog.Level, msg string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.cfg.JSON && level >= slog.LevelWarn {
		u.warnings = append(u.warnings, msg)
	}
	if u.file != nil {
		u.file.Log(nil, level, clean(msg))
	}
	if u.cfg.JSON || level == slog.LevelDebug && !u.cfg.Verbose || u.cfg.Quiet && level < slog.LevelWarn {
		return
	}
	if u.active > 0 && u.interactive() {
		fmt.Fprint(u.terminal, "\r\033[K")
	}
	fmt.Printf("%s %s\n", time.Now().Format("15:04:05"), msg)
}
func (u *output) Write(b []byte) (int, error) {
	u.log(slog.LevelWarn, strings.TrimSpace(string(b)))
	return len(b), nil
}
func count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}
func (u *output) progress(e engine.Progress) {
	if e.Stage == "discovered" {
		u.discovered, u.containers = e.Services, e.Replicas
		u.log(slog.LevelInfo, "Found "+count(e.Replicas, "container")+" across "+count(e.Services, "service"))
		u.log(slog.LevelDebug, fmt.Sprintf("Parallelism: %d", u.cfg.Parallel))
		return
	}
	u.activity(e)
	level := slog.LevelInfo
	detail := clean(e.Target) + ": " + e.Stage
	if e.Elapsed > 0 {
		detail += " in " + elapsed(e.Elapsed)
		level = slog.LevelDebug
	} else {
		detail += " " + clean(e.Image) + " (" + count(e.Replicas, "replica") + ")"
		if e.Stage == "preflight" || e.Stage == "pull" || e.Stage == "check" {
			level = slog.LevelDebug
		}
	}
	u.log(level, detail)
}

func (u *output) interactive() bool {
	return u.terminal != nil && !u.cfg.Verbose && !u.cfg.JSON && !u.cfg.Quiet
}

// Measure the union of active intervals within a phase, even when replicas
// finish out of order. Pulls and deployments may overlap each other.
type phase struct {
	active, done int
	start        time.Time
	busy         time.Duration
}

type operation struct {
	stage, target, method string
	start                 time.Time
	duration              time.Duration
}

func (op operation) describe(d time.Duration) string {
	label := op.stage
	if op.method != "" {
		label = op.method
	}
	return clean(op.target) + " · " + label + " · " + elapsed(d)
}

func (u *output) checkMethod(target, method string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for i, op := range u.running {
		if op.stage == "check" && op.target == target {
			// A lookup may switch from HTTPS to the CLI.
			u.running[i].method, _, _ = strings.Cut(method, " · ")
			return
		}
	}
}

func (u *output) finish(e engine.Progress) {
	for i, op := range u.running {
		if op.stage != e.Stage || op.target != e.Target {
			continue
		}
		u.running = slices.Delete(u.running, i, i+1)
		if u.cfg.Verbose {
			op.duration = e.Elapsed
			u.slowest = append(u.slowest, op)
			slices.SortStableFunc(u.slowest, func(a, b operation) int { return cmp.Compare(b.duration, a.duration) })
			u.slowest = u.slowest[:min(len(u.slowest), 3)]
		}
		return
	}
}

func (u *output) activity(e engine.Progress) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.phases == nil {
		u.phases = make(map[string]*phase)
	}
	p := u.phases[e.Stage]
	if p == nil {
		p = &phase{}
		u.phases[e.Stage] = p
	}
	if e.Elapsed == 0 {
		if p.active == 0 {
			p.start = time.Now()
		}
		p.active++
		u.active++
		if e.Target != "" {
			u.running = append(u.running, operation{stage: e.Stage, target: e.Target, start: time.Now()})
		}
	} else {
		p.active--
		p.done++
		u.active--
		u.finish(e)
		if p.active == 0 {
			p.busy += time.Since(p.start)
		}
	}
	if u.interactive() {
		u.draw()
	}
}

func (u *output) phaseSummary(final bool) string {
	var parts []string
	for _, name := range strings.Fields("preflight check pull stop hook deploy health rollback notify") {
		if p := u.phases[name]; p != nil {
			if final {
				parts = append(parts, name+" "+elapsed(p.busy))
			} else {
				parts = append(parts, fmt.Sprintf("%s %d done/%d active", name, p.done, p.active))
			}
		}
	}
	if !final && len(u.running) > 0 {
		op := u.running[0]
		parts = append(parts, "Waiting for "+op.describe(time.Since(op.start)))
	}
	return strings.Join(parts, " · ")
}

func (u *output) monitor() func() {
	if u.cfg.JSON || u.cfg.Quiet {
		return func() {}
	}
	interval := 15 * time.Second
	if u.interactive() {
		interval = time.Second
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTicker(interval)
		defer timer.Stop()
		for {
			select {
			case <-stop:
				return
			case <-timer.C:
				u.mu.Lock()
				if u.interactive() {
					if u.active > 0 {
						u.draw()
					}
					u.mu.Unlock()
				} else {
					msg := u.phaseSummary(false)
					u.mu.Unlock()
					u.log(slog.LevelInfo, "Elapsed "+elapsed(time.Since(u.start))+" · "+msg)
				}
			}
		}
	}()
	return func() { close(stop); <-done }
}

func (u *output) draw() {
	fmt.Fprint(u.terminal, "\r\033[K")
	if u.active > 0 {
		if len(u.running) > 0 {
			op := u.running[0]
			if d := time.Since(op.start); d >= 5*time.Second {
				fmt.Fprintf(u.terminal, "Waiting for %s", op.describe(d))
				return
			}
		}
		action := "Working"
		if u.cfg.Mode == "check" {
			action = "Checking registry"
		}
		fmt.Fprintf(u.terminal, "%s · %s active · %s", action, count(u.active, "operation"), elapsed(time.Since(u.start)))
	}
}

func elapsed(d time.Duration) string {
	if d < time.Second {
		return max(time.Millisecond, d.Round(time.Millisecond)).String()
	}
	if d >= time.Minute {
		d = d.Round(time.Second)
		return fmt.Sprintf("%dm %ds", d/time.Minute, d%time.Minute/time.Second)
	}
	return fmt.Sprintf("%.2fs", d.Seconds())
}
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, s)
}
func dash(s string) string {
	if s == "" {
		return "-"
	}
	return clean(s)
}
func human(s string) string {
	switch s {
	case "updated":
		return "Updated"
	case "manual_rollback":
		return "Previous image restored"
	case "ready":
		return "Ready"
	case "blocked":
		return "Blocked"
	case "local_build":
		return "Skipped · locally built image"
	case "eligible":
		return "Eligible"
	case "no_change":
		return "Up to date"
	case "available":
		return "Update available"
	case "known_bad":
		return "Previously rejected image"
	case "minimum_age":
		return "Waiting for minimum age"
	case "update_limit":
		return "Deferred by update limit"
	case "circuit_open":
		return "Deferred after consecutive failures"
	case "group_aborted":
		return "Group blocked"
	case "not_compose_managed":
		return "Not managed by Compose"
	case "skipped":
		return "Neither update nor notify enabled"
	}
	return strings.ReplaceAll(s, "_", " ")
}
func (u *output) table(rows []serviceView) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SERVICE\tPROJECT\tIMAGE\tVERSION\tREPLICAS\tHEALTH\tUPDATE\tNOTIFY\tPOLICY")
	yn := map[bool]string{true: "yes", false: "no"}
	for _, v := range rows {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d/%d\t%s\t%s\t%s\t%s\n", dash(v.Service), dash(v.Project), dash(v.Image), versionOrID(v.Version, v.Current), v.Running, v.Replicas, dash(v.Health), yn[v.Update], yn[v.Notify], dash(strings.Join(v.Policy, ", ")))
	}
	w.Flush()
	if u.cfg.Verbose {
		for _, v := range rows {
			fmt.Printf("%s/%s  image=%s  notified=%s  files=%s  routes=%s\n", clean(v.Project), clean(v.Service), versionOrID("", v.Current), versionOrID("", v.Cached), dash(strings.Join(v.Files, ", ")), dash(strings.Join(v.Channels, ", ")))
			for _, c := range v.Containers {
				parts := strings.Fields(clean(c))
				if len(parts) > 1 {
					parts[1] = versionOrID("", parts[1])
				}
				fmt.Println("  ", strings.Join(parts, " "))
			}
		}
	}
}
func deliverySummary(r notify.Report) string {
	text := fmt.Sprintf("Notifications: %d delivered, %d pending (%d failed this pass)", r.Delivered, r.Pending, r.Failed)
	if len(r.RateLimited) > 0 {
		text += " · rate limited: " + strings.Join(r.RateLimited, ", ")
	}
	return text
}

type serviceSummary struct {
	Discovered int `json:"discovered"`
	Filtered   int `json:"filtered"`
	Selected   int `json:"selected"`
	Checked    int `json:"checked"`
	Disabled   int `json:"disabled"`
	LocalBuild int `json:"local_build"`
}

func (u *output) summary(rows []serviceView) serviceSummary {
	s := serviceSummary{Discovered: u.discovered, Filtered: u.discovered - len(rows)}
	for _, r := range rows {
		if r.Status == engine.Skipped {
			s.Disabled++
		}
		if r.Checked {
			s.Checked++
		}
		if r.Status == engine.LocalBuild {
			s.LocalBuild++
		}
	}
	s.Selected = len(rows) - s.Disabled
	return s
}

func (u *output) report(rows []serviceView, n int, err error) error {
	d := time.Since(u.start)
	summary := u.summary(rows)
	if err != nil && len(rows) == 0 {
		summary.Filtered = 0
	}
	if u.file != nil {
		if err != nil {
			u.file.Error("run failed", "error", err.Error())
		}
		for _, r := range rows {
			level := slog.LevelInfo
			if r.Reason != "" && r.Status != engine.Paused {
				level = slog.LevelError
			}
			u.file.Log(nil, level, "service outcome", "project", r.Project, "service", r.Service, "status", r.Status, "duration_ms", r.Duration, "reason", r.Reason)
		}
	}
	if u.cfg.JSON {
		obj := map[string]any{"mode": u.cfg.Mode, "services": rows, "summary": summary, "notified": n, "duration_ms": d.Milliseconds(), "success": err == nil}
		if err != nil {
			obj["error"] = err.Error()
		}
		if len(u.phases) > 0 {
			ms := map[string]int64{}
			for name, p := range u.phases {
				ms[name] = p.busy.Round(time.Millisecond).Milliseconds()
			}
			obj["phase_ms"] = ms
		}
		if u.notifications != nil {
			obj["notifications"] = u.notifications
		}
		if len(u.warnings) > 0 {
			obj["warnings"] = u.warnings
		}
		if e := json.NewEncoder(os.Stdout).Encode(obj); e != nil {
			return e
		}
		return err
	}
	if u.cfg.Mode == "list" {
		u.table(rows)
		return err
	}
	if len(u.phases) > 0 && (u.cfg.Verbose || d >= 15*time.Second) {
		u.log(slog.LevelInfo, "Phase times · "+u.phaseSummary(true))
	}
	if u.cfg.Verbose && len(u.slowest) > 0 {
		var lines []string
		for _, op := range u.slowest {
			lines = append(lines, op.describe(op.duration))
		}
		u.log(slog.LevelDebug, "Slowest operations · "+strings.Join(lines, " | "))
	}
	counts := map[string]int{}
	var updates, notifications int
	for _, v := range rows {
		if v.Status == engine.Skipped && u.cfg.Mode != "explain" {
			continue
		}
		counts[string(v.Status)]++
		if v.Status == engine.Ready {
			if v.Update {
				updates++
			}
			if v.Notify {
				notifications++
			}
		}
		text := human(string(v.Status))
		if v.Recovery != "" {
			text += " (" + human(v.Recovery) + ")"
		}
		if v.Reason != "" {
			text += " — " + v.Reason
		}
		if len(v.Policy) > 0 && (u.cfg.Verbose || u.cfg.Mode == "explain") {
			text += " [" + strings.Join(v.Policy, ", ") + "]"
		}
		if v.Duration > 0 {
			text += fmt.Sprintf(" · %s", elapsed(time.Duration(v.Duration)*time.Millisecond))
		}
		level := slog.LevelInfo
		if v.Status == engine.Blocked || v.Reason != "" && u.cfg.Mode != "explain" && v.Status != engine.OutsideWindow && v.Status != engine.Paused || v.Recovery != "" {
			level = slog.LevelError
		}
		if u.cfg.Quiet && level < slog.LevelWarn && v.Status != engine.Updated && v.Status != engine.ManualRollback && v.Status != engine.Available {
			continue
		}
		if v.Replicas > 1 {
			text += fmt.Sprintf(" · %d replicas", v.Replicas)
		}
		label := strings.TrimPrefix(v.Project+"/"+v.Service, "/")
		switch v.Status {
		case engine.NoChange:
			text += " · " + versionOrID(v.Version, v.Current)
		case engine.Available:
			text += " · running " + versionOrID(v.Version, v.Current)
		}
		msg := clean(label + ": " + text)
		out, useColor := os.Stdout, u.color
		if level == slog.LevelError {
			out, useColor = os.Stderr, u.errorColor
		}
		if useColor {
			color := "36"
			if level == slog.LevelError {
				color = "31"
			} else if v.Status == engine.Updated || v.Status == engine.NoChange {
				color = "32"
			}
			msg = "\033[" + color + "m" + msg + "\033[0m"
		}
		fmt.Fprintf(out, "%s %s\n", time.Now().Format("15:04:05"), msg)
	}
	text := fmt.Sprintf("%d discovered · %d selected", summary.Discovered, summary.Selected)
	preview := u.cfg.Mode == "dry-run" || u.cfg.Mode == "explain"
	if preview {
		text += fmt.Sprintf(" · %d ready to update, %d ready to notify", updates, notifications)
	} else {
		if u.cfg.Mode != "rollback" {
			text += fmt.Sprintf(" · %d checked", summary.Checked)
		}
		if u.cfg.Mode != "check" {
			text += fmt.Sprintf(" · %d updated · %d notified", counts["updated"], n)
		}
		text += fmt.Sprintf(" · %d up to date", counts["no_change"])
	}
	for _, k := range strings.Fields("available unknown blocked paused outside_window constraint_blocked group_aborted update_limit circuit_open minimum_age cooldown known_bad update_failed unhealthy manual_rollback peer_checked not_compose_managed") {
		if counts[k] > 0 {
			text += fmt.Sprintf(" · %d %s", counts[k], strings.ReplaceAll(k, "_", "-"))
		}
	}
	if summary.LocalBuild > 0 {
		text += " · " + count(summary.LocalBuild, "local build")
	}
	if summary.Disabled > 0 {
		text += fmt.Sprintf(" · %d disabled", summary.Disabled)
	}
	if summary.Filtered > 0 {
		text += fmt.Sprintf(" · %d filtered", summary.Filtered)
	}
	if preview {
		u.log(slog.LevelInfo, text+" (no pulls)")
	} else {
		u.log(slog.LevelInfo, text+" · "+elapsed(d))
		if r := u.notifications; r != nil && (r.Delivered > 0 || r.Pending > 0 || len(r.RateLimited) > 0) {
			level := slog.LevelInfo
			if r.Pending > 0 {
				level = slog.LevelWarn
			}
			u.log(level, deliverySummary(*r))
		}
	}
	return err
}

func (u *output) metrics(path string, rows []serviceView, success bool, d time.Duration) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".hoist-metrics-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	ok, updated, failed, rollback, blocked := 0, 0, 0, 0, 0
	if success {
		ok = 1
	}
	for _, r := range rows {
		if r.Status == engine.Updated {
			updated++
		}
		if r.Status == engine.Blocked {
			blocked++
		}
		if r.Status == engine.Unhealthy || r.Status == engine.UpdateFailed {
			failed++
		}
		if r.Recovery == "rolled_back" || r.Status == engine.ManualRollback {
			rollback++
		}
	}
	_, err = fmt.Fprintf(f, "hoist_last_run_success %d\nhoist_last_run_duration_seconds %.6f\nhoist_services_checked %d\nhoist_containers_discovered %d\nhoist_updates_applied %d\nhoist_updates_failed %d\nhoist_rollbacks %d\nhoist_updates_blocked %d\n", ok, d.Seconds(), u.summary(rows).Checked, u.containers, updated, failed, rollback, blocked)
	if err == nil {
		err = f.Chmod(0644)
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func logger(w io.Writer, c config.Runtime) *slog.Logger {
	var level slog.Level
	_ = level.UnmarshalText([]byte(c.LogLevel))
	opts := &slog.HandlerOptions{Level: level}
	if c.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
