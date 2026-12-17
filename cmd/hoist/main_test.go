package main

import (
	"context"
	"testing"
)

func TestModes(t *testing.T) {
	t.Setenv("HOIST_CONFIG", t.TempDir()+"/missing")
	for _, c := range []struct {
		args []string
		code int
	}{{[]string{"--version"}, 0}, {[]string{"--help"}, 0}, {[]string{"--check-config"}, 2}, {[]string{"", "--dry-run"}, 2}} {
		if got := run(context.Background(), c.args); got != c.code {
			t.Error(c.args, got)
		}
	}
}

func TestManagedUpdate(t *testing.T) {
	old := upgrade
	defer func() { upgrade = old }()
	upgrade = "brew upgrade hoist"
	for _, args := range [][]string{{"--update", "--force"}, {"--update", "--dry-run"}} {
		if got := run(context.Background(), args); got != 1 {
			t.Fatalf("%v: exit %d", args, got)
		}
	}
}
