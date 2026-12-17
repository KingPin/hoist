package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/state"
)

func TestReadOnlyDoctor(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("FIXTURE", dir)
	for name, body := range map[string]string{
		"systemctl": `echo "ActiveState=active"
echo "UnitFileState=enabled"
echo "NextElapseUSecRealtime=tomorrow"`,
		"launchctl": `exit 0`,
		"docker": `case "$*" in
 'context show') echo default;;
 'compose version --short') echo 2.27;;
 'version --format '*) echo '28 linux/amd64';;
 'ps --format '*) echo aaa;;
 'inspect aaa') echo '[{"Id":"aaa","Name":"/app-1","Image":"old","Config":{"Image":"app:latest","Labels":{"com.docker.compose.project":"one","com.docker.compose.service":"app","com.sumguy.hoist.update":"true","com.docker.compose.project.working_dir":"'$FIXTURE'","com.docker.compose.project.config_files":"'$FIXTURE'/compose.yaml","com.docker.compose.config-hash":"stable"}},"State":{"Status":"running"}}]';;
 'compose '*'config --format json') echo '{"services":{"app":{"image":"app:latest"}}}';;
 'compose '*'config --hash app') echo 'app stable';;
 'image inspect old') echo '[{"Id":"old"}]';;
 'compose '*'ps --all -q app') echo aaa;;
 *) echo "$*" >> "$FIXTURE/unexpected"; exit 42;;
esac`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(dir, "hoist.conf")
	if err := os.WriteFile(cfg, []byte("TAG=private"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfg, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(dir, "cache")
	opts := config.Options{"CONFIG": cfg, "CACHE_LOCATION": cache, "GLOBAL_GENERIC_WEBHOOK": "https://example.invalid/private"}
	opts["UPDATE_CHECK"] = "notify"
	opts["UPDATE_CHECK_UID"] = fmt.Sprint(os.Geteuid())
	client := docker.Client{Binary: filepath.Join(dir, "docker"), Timeout: time.Second}
	findings, err := doctor(context.Background(), client, opts)
	if err != nil {
		t.Fatal(err, findings)
	}
	text := fmt.Sprint(findings)
	for _, want := range []string{"automatic Hoist release checks enabled", "one/app", "1 discovered service, 1 selected service", "no health check", "rollback", "0600", "linux/amd64"} {
		if !strings.Contains(text, want) {
			t.Error(want, findings)
		}
	}
	if strings.Contains(text, "private") {
		t.Error("secret in findings")
	}
	if runtime.GOOS == "linux" && !strings.Contains(text, "tomorrow") {
		t.Error("missing timer details", findings)
	}
	for _, p := range []string{cache, filepath.Join(dir, "unexpected")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Error("unexpected write", p)
		}
	}
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "service-x.json"), []byte(`{"Phase":"hook","Candidate":"new"}`), 0600); err != nil {
		t.Fatal(err)
	}
	history := filepath.Join(cache, "history-"+state.Key("one", dir, "app")+".json")
	if err := os.WriteFile(history, []byte("malformed"), 0600); err != nil {
		t.Fatal(err)
	}
	opts["UPDATE_CHECK_UID"] = fmt.Sprint(os.Geteuid() + 1)
	findings, err = doctor(context.Background(), client, opts)
	if !strings.Contains(fmt.Sprint(findings), "automatic Hoist release checks skipped") {
		t.Error(findings)
	}
	if !strings.Contains(fmt.Sprint(findings), "unreadable deployment history") {
		t.Error(findings)
	}
	if err == nil || !strings.Contains(fmt.Sprint(findings), "service-x.json") {
		t.Error("missing interrupted deployment", findings)
	}
}

func TestDoctorMissingDocker(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	cache := filepath.Join(dir, "cache")
	if err := os.Symlink(dir, cache); err != nil {
		t.Fatal(err)
	}
	findings, err := doctor(context.Background(), docker.Client{Binary: "missing"}, config.Options{"CACHE_LOCATION": cache})
	if err == nil {
		t.Fatal("accepted unavailable Docker")
	}
	failed := map[string]bool{}
	for _, f := range findings {
		if f.Status == "error" {
			failed[f.Check] = true
		}
	}
	if !failed["docker"] || !failed["cache"] {
		t.Fatal(findings)
	}
}

func TestDoctorSummary(t *testing.T) {
	findings := []Finding{{Check: "context", Status: "ok", Detail: "default"}}
	var b strings.Builder
	if err := printDoctor(&b, findings, true); err != nil || b.String() != "0 warnings · 0 errors\n" {
		t.Fatal(b.String(), err)
	}
	findings = append(findings, Finding{Check: "demo/web", Status: "warning", Service: &doctorService{Running: 2, Replicas: 2, Health: "no health check", Rollback: "disabled", Preflight: "failed", Notes: "invalid\nproject"}})
	for _, quiet := range []bool{false, true} {
		b.Reset()
		if err := printDoctor(&b, findings, quiet); err != nil {
			t.Fatal(err)
		}
		text := b.String()
		if strings.Count(text, "demo/web") != 1 || strings.Contains(text, "default") == quiet {
			t.Fatal(text)
		}
		for _, want := range []string{"2/2", "no health check", "disabled", "failed", "invalid project", "1 warning · 0 errors"} {
			if !strings.Contains(text, want) {
				t.Error(want, text)
			}
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	w.Close()
	if printDoctor(w, findings, false) == nil {
		t.Fatal("output failure ignored")
	}
}

func TestDoctorRecoveryReadiness(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "delivery-v2.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Options{"PRUNE_IMAGES": "true", "KEEP_PREVIOUS_IMAGES": "0", "CACHE_LOCATION": dir}
	inspect := func() string {
		findings, _ := doctor(context.Background(), docker.Client{Binary: "missing"}, cfg)
		return fmt.Sprint(findings)
	}
	text := inspect()
	for _, want := range []string{"temporary directory", "invalid delivery journal", "daemon-wide", "no previous images"} {
		if !strings.Contains(text, want) {
			t.Error(want, text)
		}
	}
	dst := filepath.Join(dir, "new", "state")
	cfg["MIGRATE_TO"] = dst
	if text := inspect(); !strings.Contains(text, "will migrate to "+dst) {
		t.Fatal(text)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	cfg["MIGRATE_TO"] = filepath.Join(dir, "delivery-v2.json", "state")
	if text := inspect(); !strings.Contains(text, "migration error cannot create") {
		t.Fatal(text)
	}
}

func TestDuplicateSchedules(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\n[ \"$1\" = --system ] || exit 1\necho ActiveState=active\necho UnitFileState=enabled\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cron := filepath.Join(dir, "hoist")
	for _, line := range []string{"# 0 6 * * * root /usr/local/bin/hoist", "0 6 * * * root echo hoist", "0 6 * * * root /usr/local/bin/hoist", "@daily root '/usr/bin/hoist' --tag private"} {
		if err := os.WriteFile(cron, []byte(line), 0600); err != nil {
			t.Fatal(err)
		}
		text := fmt.Sprint(linuxSchedules(context.Background(), cron))
		if strings.Contains(text, "duplicate") != (!strings.HasPrefix(line, "#") && strings.Contains(line, "bin/hoist")) || strings.Contains(text, "private") {
			t.Fatal(line, text)
		}
	}
}
