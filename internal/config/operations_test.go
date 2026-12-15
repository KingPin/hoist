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

func TestPhaseLimits(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hoist.conf")
	for _, limit := range []string{"-1", "bad", "0", "2", "10"} {
		if err := os.WriteFile(p, []byte("PULL_PARALLEL="+limit+"\nDEPLOY_PARALLEL=1\n"), 0600); err != nil {
			t.Fatal(err)
		}
		o, err := Parse([]string{"--config", p, "--parallel", "4"}, "hoist")
		if limit == "-1" || limit == "bad" {
			if err == nil {
				t.Fatal(limit)
			}
			continue
		}
		want := 4
		if limit == "2" {
			want = 2
		}
		if err != nil || o.Runtime().PullParallel != want || o.Runtime().DeployParallel != 1 {
			t.Fatal(limit, o, err)
		}
	}
}

func TestUnattendedOptions(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hoist.conf")
	parse := func(body string, args ...string) (Options, error) {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return Parse(append([]string{"--config", p}, args...), "hoist")
	}
	for _, bad := range []string{"UPDATE_CHECK_UID=root", "UPDATE_CHECK_UID=-1", "MAX_UPDATES_PER_RUN=-1", "MAX_CONSECUTIVE_FAILURES=abc"} {
		if _, err := parse(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	const settings = "UPDATE_CHECK=notify\nDISCORD_ACCOUNT=auto\nUPDATE_CHECK_UID=0\nMAX_UPDATES_PER_RUN=5\nMAX_CONSECUTIVE_FAILURES=2\nPARALLEL=4\n"
	o, err := parse(settings)
	r := o.Runtime()
	if err != nil || o["UPDATE_CHECK_UID"] != "0" || r.MaxUpdates != 5 || r.MaxFailures != 2 || r.DeployParallel != 1 || r.PullParallel != 4 {
		t.Fatal(o, r, err)
	}
	for _, uid := range []int{0, 1000, 1001, 1012} {
		if o.ChecksReleases(uid) != (uid == 0) || o["DISCORD_ACCOUNT"] != "auto" {
			t.Fatalf("unexpected shared config for UID %d", uid)
		}
	}
	o["UPDATE_CHECK"] = "off"
	if o.ChecksReleases(0) {
		t.Fatal("off must disable root checks too")
	}
	o, err = parse(settings, "--rollback", "demo/app")
	if err != nil || o.Runtime().MaxUpdates != 0 || o.Runtime().MaxFailures != 0 {
		t.Fatal(o, err)
	}
}
