package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/KingPin/hoist/v2/internal/state"
)

func (o Options) resolveCache(uid int) error {
	legacy := fmt.Sprintf("/tmp/hoist-%d", uid)
	if dir, explicit := o["CACHE_LOCATION"]; explicit {
		if dir == "/tmp" {
			o["CACHE_LOCATION"] = legacy
		}
		return nil
	}
	dst, err := persistentCache(uid)
	if err != nil {
		return err
	}
	return o.selectCache(legacy, dst)
}

func persistentCache(uid int) (string, error) {
	if uid == 0 {
		return "/var/lib/hoist", nil
	}
	root := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(root) {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return "", errors.New("set CACHE_LOCATION to a private absolute path when HOME is unavailable")
		}
		root = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(root, "hoist"), nil
}

func (o Options) selectCache(legacy, dst string) error {
	pending, err := state.NeedsMigration(legacy, dst)
	if err != nil {
		return err
	}
	o["CACHE_LOCATION"] = dst
	if pending {
		o["CACHE_LOCATION"] = legacy
		o["MIGRATE_TO"] = dst
	}
	return nil
}

// AcquireState switches every consumer to the new path only after migration
// succeeds. Read-only commands never create directories or take a write lock.
func (o Options) AcquireState() (func(), bool, error) {
	dir, dst := o["CACHE_LOCATION"], o["MIGRATE_TO"]
	if dst == "" {
		return state.Acquire(dir)
	}
	release, held, err := state.AcquireMigrated(dir, dst)
	if err == nil && !held {
		o["CACHE_LOCATION"] = dst
		delete(o, "MIGRATE_TO")
	}
	return release, held, err
}
