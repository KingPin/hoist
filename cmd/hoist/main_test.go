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
