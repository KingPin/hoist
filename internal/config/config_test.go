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
	if err != nil || o["TAG"] != "two" || o["GLOBAL_GENERIC_WEBHOOK"] != "https://test/?token=key" || o["LOG_FILE"] != "a $b" || o["VERBOSE"] != "true" {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"", "--dry-run"}, {"--parallel", "--list"}, {"--tag="}, {"--cron", "install", "--update"}, {"--update", "--list"}, {"--parallel", "-1"}} {
		if _, err := Parse(args, "hoist"); err == nil {
			t.Error(args)
		}
	}
}
