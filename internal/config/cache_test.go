package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCacheDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	for _, tc := range []struct{ xdg, want string }{
		{"", filepath.Join(dir, ".local/state/hoist")},
		{"relative", filepath.Join(dir, ".local/state/hoist")},
		{dir, filepath.Join(dir, "hoist")},
	} {
		t.Setenv("XDG_STATE_HOME", tc.xdg)
		if got, err := persistentCache(1000); err != nil || got != tc.want {
			t.Fatal(got, err)
		}
		if _, err := os.Stat(tc.want); !os.IsNotExist(err) {
			t.Fatal("read-only access created cache")
		}
	}
	if got, err := persistentCache(0); err != nil || got != "/var/lib/hoist" {
		t.Fatal(got, err)
	}
	p := filepath.Join(dir, "config")
	for _, value := range []string{dir, "/tmp", ""} {
		if err := os.WriteFile(p, []byte("CACHE_LOCATION="+value), 0600); err != nil {
			t.Fatal(err)
		}
		o, err := Parse([]string{"--config", p}, "hoist")
		if value == "" {
			if err == nil {
				t.Fatal("empty override accepted")
			}
			continue
		}
		want := value
		if value == "/tmp" {
			want = fmt.Sprintf("/tmp/hoist-%d", os.Geteuid())
		}
		if err != nil || o["CACHE_LOCATION"] != want || o["MIGRATE_TO"] != "" {
			t.Fatal(o, err)
		}
	}
}

func TestCacheMigration(t *testing.T) {
	src := t.TempDir()
	if err := os.Chmod(src, 0700); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "persist")
	o := defaults()
	if err := o.selectCache(src, dst); err != nil || o["CACHE_LOCATION"] != src || o["MIGRATE_TO"] != dst {
		t.Fatal(o, err)
	}
	o["LOG_FILE"] = filepath.Join(dst, "hoist.lock")
	if err := o.validateSettings(); err == nil {
		t.Fatal("output collides with destination")
	}
	delete(o, "LOG_FILE")
	release, held, err := o.AcquireState()
	if err != nil || held {
		t.Fatal(held, err)
	}
	defer release()
	if o.Runtime().Cache != dst || o["MIGRATE_TO"] != "" {
		t.Fatal(o)
	}
}
