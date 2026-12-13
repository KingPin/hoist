package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/KingPin/hoist/internal/config"
	"github.com/KingPin/hoist/internal/engine"
)

type serviceView struct {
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
	Routes     []string       `json:"notification_labels,omitempty"`
	Cached     string         `json:"last_notified_id,omitempty"`
}

func describe(r engine.Result, verbose bool) serviceView {
	s := r.Service
	v := serviceView{Project: s.Project, Service: s.Name, Image: s.Image, Current: s.Current.ID, Version: s.Current.Version, Candidate: r.Candidate.ID, Replicas: len(s.Replicas), Health: r.Health(), Update: r.Update, Notify: r.Notify, Status: r.Status, Recovery: r.Recovery, Duration: r.Duration.Milliseconds()}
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
	warnings []string
	cfg      config.Runtime
	start    time.Time
	file     *slog.Logger
	color    bool
}

func (u *output) log(level slog.Level, msg string) {
	if u.cfg.JSON && level >= slog.LevelWarn {
		u.warnings = append(u.warnings, msg)
	}
	if u.file != nil {
		u.file.Log(nil, level, clean(msg))
	}
	if u.cfg.JSON || level == slog.LevelDebug && !u.cfg.Verbose || u.cfg.Quiet && level < slog.LevelWarn {
		return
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
		u.log(slog.LevelInfo, "Found "+count(e.Replicas, "container")+" across "+count(e.Services, "service"))
		u.log(slog.LevelDebug, fmt.Sprintf("Parallelism: %d", u.cfg.Parallel))
		return
	}
	detail := fmt.Sprintf("%s: %s %s (%s)", clean(e.Target), e.Stage, clean(e.Image), count(e.Replicas, "replica"))
	level := slog.LevelDebug
	if e.Elapsed > 0 {
		detail += fmt.Sprintf(" in %s", elapsed(e.Elapsed))
	} else if e.Stage != "preflight" {
		level = slog.LevelInfo
	}
	u.log(level, detail)
}
func elapsed(d time.Duration) time.Duration { return max(time.Millisecond, d.Round(time.Millisecond)) }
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
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d/%d\t%s\t%s\t%s\t%s\n", dash(v.Service), dash(v.Project), dash(v.Image), dash(v.Version), v.Running, v.Replicas, dash(v.Health), yn[v.Update], yn[v.Notify], dash(strings.Join(v.Policy, ", ")))
	}
	w.Flush()
	if u.cfg.Verbose {
		for _, v := range rows {
			fmt.Printf("%s/%s  image=%s  notified=%s  files=%s  routes=%s\n", clean(v.Project), clean(v.Service), dash(v.Current), dash(v.Cached), dash(strings.Join(v.Files, ", ")), dash(strings.Join(v.Routes, ", ")))
			for _, c := range v.Containers {
				fmt.Println("  ", clean(c))
			}
		}
	}
}
func (u *output) report(rows []serviceView, n int, err error) error {
	d := time.Since(u.start)
	if u.file != nil {
		if err != nil {
			u.file.Error("run failed", "error", err.Error())
		}
		for _, r := range rows {
			level := slog.LevelInfo
			if r.Reason != "" {
				level = slog.LevelError
			}
			u.file.Log(nil, level, "service outcome", "project", r.Project, "service", r.Service, "status", r.Status, "duration_ms", r.Duration, "reason", r.Reason)
		}
	}
	if u.cfg.JSON {
		obj := map[string]any{"mode": u.cfg.Mode, "services": rows, "notified": n, "duration_ms": d.Milliseconds(), "success": err == nil}
		if err != nil {
			obj["error"] = err.Error()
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
	counts := map[string]int{}
	var updates, notifications int
	for _, v := range rows {
		counts[string(v.Status)]++
		if v.Status == engine.Eligible {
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
		if v.Status == engine.Skipped && u.cfg.Mode != "explain" {
			level = slog.LevelDebug
		}
		if v.Reason != "" && u.cfg.Mode != "explain" || v.Recovery != "" {
			level = slog.LevelError
		}
		if u.cfg.Quiet && level < slog.LevelWarn && v.Status != engine.Updated && v.Status != engine.ManualRollback && v.Status != engine.Available {
			continue
		}
		if v.Replicas > 1 {
			text += fmt.Sprintf(" · %d replicas", v.Replicas)
		}
		label := strings.TrimPrefix(v.Project+"/"+v.Service, "/")
		msg := clean(label + ": " + text)
		if u.color {
			color := "36"
			if level == slog.LevelError {
				color = "31"
			} else if v.Status == engine.Updated || v.Status == engine.NoChange {
				color = "32"
			}
			msg = "\033[" + color + "m" + msg + "\033[0m"
		}
		if level != slog.LevelDebug || u.cfg.Verbose {
			fmt.Printf("%s %s\n", time.Now().Format("15:04:05"), msg)
		}
	}
	if u.cfg.Mode == "dry-run" || u.cfg.Mode == "explain" {
		u.log(slog.LevelInfo, fmt.Sprintf("%d eligible to update, %d eligible to notify (no pulls)", updates, notifications))
	} else {
		text := fmt.Sprintf("%s checked, %d updated, %d notified, %d no-change", count(len(rows), "service"), counts["updated"], n, counts["no_change"])
		for _, k := range strings.Fields("available unknown skipped paused constraint_blocked group_aborted minimum_age cooldown known_bad update_failed unhealthy manual_rollback not_compose_managed") {
			if counts[k] > 0 {
				text += fmt.Sprintf(", %d %s", counts[k], strings.ReplaceAll(k, "_", "-"))
			}
		}
		u.log(slog.LevelInfo, fmt.Sprintf("%s · %s", text, elapsed(d)))
	}
	return err
}

func metrics(path string, rows []serviceView, success bool, d time.Duration) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".hoist-metrics-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	ok, total, updated, failed, rollback := 0, 0, 0, 0, 0
	if success {
		ok = 1
	}
	for _, r := range rows {
		total += r.Replicas
		if r.Status == engine.Updated {
			updated++
		}
		if r.Status == engine.Unhealthy || r.Status == engine.UpdateFailed {
			failed++
		}
		if r.Recovery == "rolled_back" || r.Status == engine.ManualRollback {
			rollback++
		}
	}
	_, err = fmt.Fprintf(f, "hoist_last_run_success %d\nhoist_last_run_duration_seconds %.6f\nhoist_services_checked %d\nhoist_containers_discovered %d\nhoist_updates_applied %d\nhoist_updates_failed %d\nhoist_rollbacks %d\n", ok, d.Seconds(), len(rows), total, updated, failed, rollback)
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
