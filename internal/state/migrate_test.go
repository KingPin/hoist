package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrate(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "old"), filepath.Join(root, "persist", "hoist")
	if ok, err := NeedsMigration(src, dst); err != nil || ok {
		t.Fatal(ok, err)
	}
	old, held, err := Acquire(src)
	if held || err != nil {
		t.Fatal(held, err)
	}
	for _, name := range []string{"holds.json", "delivery-v2.json", "release-v2.json", "history-a.json", "service-b.json", "unrelated"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, held, err := AcquireMigrated(src, dst); !held || err != nil {
		t.Fatal(held, err)
	}
	old()
	if ok, err := NeedsMigration(src, dst); err != nil || !ok {
		t.Fatal(ok, err)
	}
	release, held, err := AcquireMigrated(src, dst)
	if held || err != nil {
		t.Fatal(held, err)
	}
	for _, dir := range []string{src, dst} {
		if _, held, err := Acquire(dir); !held || err != nil {
			t.Fatal(held, err)
		}
		for _, name := range []string{"holds.json", "delivery-v2.json", "release-v2.json", "history-a.json", "service-b.json"} {
			path := filepath.Join(dir, name)
			if b, err := os.ReadFile(path); err != nil || string(b) != name {
				t.Fatal(path, err)
			}
			if st, err := os.Stat(path); err != nil || dir == dst && st.Mode().Perm() != 0600 {
				t.Fatal(st, err)
			}
		}
	}
	release()
	if _, err := os.Stat(filepath.Join(dst, "unrelated")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if ok, err := NeedsMigration(src, dst); err != nil || ok {
		t.Fatal(ok, err)
	}
	// A concurrent process may have parsed its configuration before migration.
	if err := os.Remove(filepath.Join(dst, "service-b.json")); err != nil {
		t.Fatal(err)
	}
	release, held, err = AcquireMigrated(src, dst)
	if held || err != nil {
		t.Fatal(held, err)
	}
	release()
	if _, err := os.Stat(filepath.Join(dst, "service-b.json")); !os.IsNotExist(err) {
		t.Fatal("resurrected stale record")
	}
}

func TestMigrationRefusesUnsafeSourceAndConflicts(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "old"), filepath.Join(root, "new")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(src, "service-b.json")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AcquireMigrated(src, dst); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("partial state published")
	}
	if err := os.Mkdir(dst, 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AcquireMigrated(src, dst); err == nil {
		t.Fatal("existing destination accepted")
	}
}
