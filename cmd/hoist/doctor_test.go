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

	"github.com/KingPin/hoist/internal/config"
	"github.com/KingPin/hoist/internal/docker"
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
	client := docker.Client{Binary: filepath.Join(dir, "docker"), Timeout: time.Second}
	findings, err := doctor(context.Background(), client, opts)
	if err != nil {
		t.Fatal(err, findings)
	}
	text := fmt.Sprint(findings)
	for _, want := range []string{"one/app", "no health check", "rollback", "0600", "linux/amd64"} {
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
	findings, err = doctor(context.Background(), client, opts)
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
