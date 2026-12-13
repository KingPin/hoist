package state

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestLockRelease(t *testing.T) {
	if path := os.Getenv("HOIST_TEST_LOCK"); path != "" {
		release, held, err := Acquire(path)
		if err != nil || held {
			t.Fatal(err)
		}
		defer release()
		os.WriteFile(filepath.Join(path, "ready"), nil, 0600)
		time.Sleep(time.Minute)
		return
	}
	dir := filepath.Join(t.TempDir(), "cache")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockRelease$")
	cmd.Env = append(os.Environ(), "HOIST_TEST_LOCK="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		time.Sleep(time.Millisecond * 10)
	}
	if _, held, err := Acquire(dir); !held || err != nil {
		t.Fatal(held, err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	release, held, err := Acquire(dir)
	if held || err != nil {
		t.Fatal(held, err)
	}
	release()
	path := filepath.Join(dir, "hoist.lock")
	os.Remove(path)
	os.Symlink(filepath.Join(dir, "ready"), path)
	if _, _, err = Acquire(dir); err == nil {
		t.Fatal("symlink accepted")
	}
}
func TestStore(t *testing.T) {
	dir := t.TempDir()
	key := Key("a", "b", "c")
	if key == Key("a", "bc", "") {
		t.Fatal("collision")
	}
	record := Record{Phase: "hook", Candidate: "img"}
	if err := Save(dir, key, record); err != nil {
		t.Fatal(err)
	}
	if r, err := Load(dir, key); err != nil || r != record {
		t.Fatal(fmt.Sprint(r, err))
	}
}
