package state

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const migrated = ".migrated-v2"

// NeedsMigration also lets read-only commands see the old records until the
// entire new directory has been published. Never merge two existing caches.
func NeedsMigration(src, dst string) (bool, error) {
	if _, err := os.Lstat(src); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	if st, err := os.Lstat(filepath.Join(dst, migrated)); err == nil && st.Mode().IsRegular() {
		return false, nil
	}
	return false, fmt.Errorf("both %s and %s exist, verify recovery state and set CACHE_LOCATION explicitly", src, dst)
}

// AcquireMigrated keeps the old lock through the first run and carries the
// new lock across the atomic rename. The two directories may be on different
// filesystems, so staging must happen beside dst.
func AcquireMigrated(src, dst string) (func(), bool, error) {
	old, held, err := lockDirectory(src)
	if held || err != nil {
		return nil, held, err
	}
	pending, err := NeedsMigration(src, dst)
	if err != nil || !pending {
		old()
		if err != nil {
			return nil, false, err
		}
		return Acquire(dst)
	}
	release, err := migrate(src, dst)
	if err != nil {
		old()
		return nil, false, err
	}
	return func() { release(); old() }, false, nil
}

func migrate(src, dst string) (func(), error) {
	entries, err := os.ReadDir(src)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(parent, ".hoist-state-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if stage != "" {
			os.RemoveAll(stage)
		}
	}()
	for _, e := range entries {
		name := e.Name()
		if name != "holds.json" && name != "delivery-v2.json" && name != "release-v2.json" &&
			!(strings.HasSuffix(name, ".json") && (strings.HasPrefix(name, "history-") || strings.HasPrefix(name, "service-"))) {
			continue
		}
		if !e.Type().IsRegular() {
			return nil, fmt.Errorf("refusing non-regular state file %s", name)
		}
		if err := copyRecord(filepath.Join(src, name), filepath.Join(stage, name)); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(stage, migrated), nil, 0600); err != nil {
		return nil, err
	}
	release, held, err := lockDirectory(stage)
	if err != nil {
		return nil, err
	}
	if held {
		return nil, errors.New("unexpected lock on migration staging directory")
	}
	if err := os.Rename(stage, dst); err != nil {
		release()
		return nil, err
	}
	stage = ""
	return release, nil
}

func copyRecord(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}
