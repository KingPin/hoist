package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSchedule(t *testing.T) {
	o := map[string]string{"USER": "root", "CONFIG": "/tmp/a b", "TAG": "a'b%$", "ONLY": "web", "EXCLUDE": "db", "SCHEDULE": "weekly"}
	lines, err := render(context.Background(), o, "/usr/bin/hoist", "cron", false)
	if err != nil || !strings.Contains(lines[0], `0 3 * * 0 root '/usr/bin/hoist' '--config' '/tmp/a b' '--tag' 'a'\''b\%$' '--only' 'web' '--exclude' 'db'`) {
		t.Fatal(lines, err)
	}
	lines, err = render(context.Background(), o, "/usr/bin/hoist", "systemd", false)
	if err != nil || !strings.Contains(lines[0], "User=root\n") || !strings.Contains(lines[0], `"a'b%%$$"`) || !strings.Contains(lines[1], "OnCalendar=Sun *-*-* 03:00:00") {
		t.Fatal(lines, err)
	}
	o["DOCKER_HOST"] = "unix:///run/user/1000/docker.sock"
	lines, err = render(context.Background(), o, "/usr/bin/hoist", "systemd", true)
	if err != nil || strings.Contains(lines[0], "User=") || !strings.Contains(lines[0], `Environment="DOCKER_HOST=unix:///run/user/1000/docker.sock"`) {
		t.Fatal(lines, err)
	}
	for key, value := range map[string]string{"SCHEDULE": "@daily\nBAD", "USER": "bad;rm", "CONFIG": "a\rb", "TAG": "bad\nTAG", "ONLY": "\x00"} {
		before := o[key]
		o[key] = value
		if _, err := render(context.Background(), o, "/hoist", "cron", false); err == nil {
			t.Errorf("accepted %s", key)
		}
		o[key] = before
	}
}

func TestUserSchedule(t *testing.T) {
	if runtime.GOOS == "darwin" {
		err := Run(context.Background(), map[string]string{"CRON": "install"})
		if err == nil || !strings.Contains(err.Error(), "launchd") {
			t.Fatalf("expected launchd instructions, got %v", err)
		}
		return
	}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\necho \"$@\" >> \"$XDG_CONFIG_HOME/calls\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	o := map[string]string{"CRON": "install", "SCOPE": "user", "SCHEDULE": "hourly", "DRY_RUN": "true"}
	check := func(action string, ok bool) {
		t.Helper()
		o["CRON"] = action
		if err := Run(context.Background(), o); (err == nil) != ok {
			t.Fatalf("%s: %v", action, err)
		}
	}
	check("install", true)
	check("status", false)
	o["DRY_RUN"] = "false"
	check("install", true)
	check("status", true)
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if !strings.Contains(string(calls), "--user enable --now hoist.timer") || !strings.Contains(string(calls), "--user show hoist.timer") {
		t.Fatal(string(calls))
	}
	check("remove", true)
	check("status", false)
	if err := os.WriteFile(filepath.Join(dir, "systemd/user/hoist.timer"), []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	check("install", false)
	check("remove", false)
}

func TestCronBounds(t *testing.T) {
	for _, expr := range []string{"65 * * * *", "0 24 * * *", "0 0 0 * *", "0 0 1 FOO *", "0 0 * * 8", "0 0 * * FRI-MON", "0 0 * * */0"} {
		if _, err := schedule(context.Background(), "cron", expr); err == nil {
			t.Error("accepted", expr)
		}
	}
	if _, err := schedule(context.Background(), "cron", "0,30 0-6 * JAN-DEC MON-FRI"); err != nil {
		t.Fatal(err)
	}
}

func TestMissingBus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("PATH", dir)
	o := map[string]string{"CRON": "install", "SCOPE": "user", "SCHEDULE": "hourly"}
	if err := Run(context.Background(), o); err == nil {
		t.Fatal("no user bus")
	}
	if _, err := os.Stat(filepath.Join(dir, "systemd")); !os.IsNotExist(err) {
		t.Fatal("wrote before probing")
	}
	o["USER"] = "root"
	o["CRON"] = "print"
	if err := Run(context.Background(), o); err == nil {
		t.Fatal("accepted --user")
	}
}
