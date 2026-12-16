package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hoist.conf")
	t.Setenv("HOIST_CONFIG", p)
	t.Setenv("SECRET", "key")
	if _, err := Parse(nil, "hoist"); err == nil {
		t.Fatal("missing file")
	}
	for _, s := range []string{"TAG=$(secret)", "TAG=foo;secret", "PARALLEL=-1", "GLOBAL_GENERIC_WEBHOOK=secret", "TAG=${BAD:-secret}", "MAINTENANCE_WINDOW=24:30-25:00"} {
		os.WriteFile(p, []byte(s), 0600)
		if _, err := Parse(nil, "hoist"); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("unsafe input %q: %v", s, err)
		}
	}
	os.WriteFile(p, []byte("GLOBAL_GENERIC_WEBHOOK=\"https://test/?token=${SECRET}\" # ok\nTAG=one\nLOG_FILE='a $b'\n"), 0600)
	o, err := Parse([]string{"--tag=two", "--parallel", "2", "--dry-run"}, "hoist")
	if err != nil || o["TAG"] != "two" || o["GLOBAL_GENERIC_WEBHOOK"] != "https://test/?token=key" || o["LOG_FILE"] != "a $b" || o.Runtime().Verbose {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"", "--dry-run"}, {"--parallel", "--list"}, {"--tag="}, {"--cron", "install", "--update"}, {"--update", "--list"}, {"--parallel", "-1"}} {
		if _, err := Parse(args, "hoist"); err == nil {
			t.Error(args)
		}
	}
}

func TestNotifyChannelSelection(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hoist.conf")
	if err := os.WriteFile(p, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOIST_CONFIG", p)
	for _, args := range [][]string{{"--test-notify", ""}, {"--test-notify="}} {
		if _, err := Parse(args, "hoist"); err == nil {
			t.Errorf("explicit empty channel would send to every destination: %q", args)
		}
	}
	for _, args := range [][]string{{"--test-notify"}, {"--test-notify", "--json"}} {
		o, err := Parse(args, "hoist")
		if err != nil || o.Runtime().Mode != "test-notify" || o.Runtime().Target != "" {
			t.Errorf("omitted channel should still select all destinations: %q: %v", args, err)
		}
	}
}

func TestCronFlags(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hoist.conf")
	os.WriteFile(p, []byte("TAG=fromfile\nPARALLEL=3\n"), 0600)
	t.Setenv("HOIST_CONFIG", p)
	if _, err := Parse([]string{"--docker-host", "tcp://other"}, "hoist"); err == nil {
		t.Fatal("scheduler flags bypassed mode check")
	}
	o, err := Parse([]string{"--cron", "print", "--only", "app"}, "hoist")
	if err != nil || o["TAG"] != "" || o["PARALLEL"] != "" || o["ONLY"] != "app" {
		t.Fatal("implicit config values frozen into schedule", err)
	}
}

func TestChannelList(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hoist.conf")
	os.WriteFile(p, []byte("WEBHOOK_ROLLUP_CHANNELS='discord, slack, generic'\n"), 0600)
	o, err := Parse([]string{"--config", p}, "hoist")
	if err != nil || o["WEBHOOK_ROLLUP_CHANNELS"] != "discord,slack,generic" {
		t.Fatal(err)
	}
}

func TestHoldAndDiskOptions(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hoist.conf")
	t.Setenv("HOIST_CONFIG", p)
	for _, line := range []string{"UNKNOWN_SETTING=secret", "MIN_FREE_SPACE_MB=-1", "MIN_FREE_SPACE_MB=2147483648"} {
		if err := os.WriteFile(p, []byte(line), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := Parse(nil, "hoist")
		if err == nil || !strings.Contains(err.Error(), strings.Split(line, "=")[0]) || strings.Contains(err.Error(), "secret") {
			t.Fatal(line, err)
		}
	}
	if err := os.WriteFile(p, []byte("MIN_FREE_SPACE_MB=1024"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{"--hold plex", "--hold plex --for 0s", "--hold plex --for -1h", "--hold plex --for 1h --dry-run", "--for 24h", "--unhold x --for 1h", "--hold x --for 1h --only x", "--hold ../a --for 1m", "--unhold a --check"} {
		if _, err := Parse(strings.Fields(args), "hoist"); err == nil {
			t.Error(args)
		}
	}
	for _, args := range []string{"--hold plex --for 24h", "--unhold media/plex"} {
		if _, err := Parse(strings.Fields(args), "hoist"); err != nil {
			t.Fatal(err)
		}
	}
}
