// Package state owns the shared v1 run lock and v2 per-service recovery records.
package state

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func Acquire(dir string) (release func(), held bool, err error) {
	if err = os.MkdirAll(dir, 0700); err != nil {
		return
	}
	return lockDirectory(dir)
}

func lockDirectory(dir string) (release func(), held bool, err error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, false, errors.New("CACHE_LOCATION must be a private directory owned by the running user (0700)")
	}
	f, err := os.OpenFile(filepath.Join(dir, "hoist.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return
	}
	return func() { f.Close() }, false, nil
}

type Record struct{ Phase, Previous, Candidate string }

func Key(parts ...string) string {
	data, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
func path(dir, key string) string { return filepath.Join(dir, "service-"+key+".json") }
func Load(dir, key string) (Record, error) {
	var r Record
	data, err := os.ReadFile(path(dir, key))
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if json.Unmarshal(data, &r) != nil || r.Phase == "" || r.Candidate == "" {
		return r, errors.New("invalid recovery record")
	}
	return r, nil
}
func Save(dir, key string, r Record) error {
	dst := path(dir, key)
	if r.Phase == "" {
		return os.Remove(dst)
	}
	return write(dir, dst, r)
}
func write(dir, dst string, r any) error {
	f, err := os.CreateTemp(dir, ".intent-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(r)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), dst)
}

// Pending checks the entire cache because a stopped service is absent from docker ps.
func Pending(dir string) (map[string]Record, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]Record{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "service-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		key := strings.TrimSuffix(strings.TrimPrefix(name, "service-"), ".json")
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("refusing recovery symlink %s", name)
		}
		rec, err := Load(dir, key)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if rec.Phase != "known_bad" {
			return nil, fmt.Errorf("interrupted %s, verify all replicas and hooks before clearing %s", rec.Phase, name)
		}
		out[key] = rec
	}
	return out, nil
}
