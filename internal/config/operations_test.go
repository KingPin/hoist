package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModesAndSecrets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hoist.conf")
	t.Setenv("HOIST_CONFIG", p)
	os.WriteFile(p, []byte("GLOBAL_DISCORD_WEBHOOK=https://test/secret\nGLOBAL_MATRIX_TOKEN=secret\n"), 0600)
	for _, args := range [][]string{{"--check", "--json"}, {"--test-notify", "slack"}, {"--explain"}, {"--doctor"}, {"--show-config"}, {"--history", "--only", "app"}, {"--rollback", "demo/app", "--force"}, {"--retry", "demo/app"}, {"--pending"}, {"--retry-notify"}, {"--list", "--verbose"}, {"--quiet", "--no-color"}} {
		o, err := Parse(args, "hoist")
		if err != nil {
			t.Error(args, err)
			continue
		}
		if strings.Contains(fmt.Sprint(o.Redacted()), "secret") {
			t.Fatal("secret exposed")
		}
	}
	for _, args := range [][]string{{"--retry", "app"}, {"--check", "--rollback", "proj/app"}, {"--dry-run", "--retry-notify"}, {"--test-notify", "--dry-run"}, {"--cron", "print", "--json"}, {"--retry", "x/y", "--exclude", "a"}, {"--history", "--check"}, {"--quiet", "--verbose"}} {
		if _, err := Parse(args, "hoist"); err == nil {
			t.Error("accepted", args)
		}
	}
}

func TestUnsafeOutput(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hoist.conf")
	for _, out := range []string{p, filepath.Join(filepath.Dir(p), "hoist.lock")} {
		os.WriteFile(p, []byte("CACHE_LOCATION="+filepath.Dir(p)+"\nMETRICS_FILE="+out+"\n"), 0600)
		if _, err := Parse([]string{"--config", p}, "hoist"); err == nil {
			t.Fatal("would overwrite configuration or lock", out)
		}
	}
}
