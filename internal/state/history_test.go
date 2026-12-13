package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistory(t *testing.T) {
	dir := t.TempDir()
	h := History{}
	for i := 0; i < 125; i++ {
		h.Add(Attempt{At: time.Unix(int64(i), 0), Target: "p/s", Result: "updated"})
	}
	if err := h.Write(dir, "test"); err != nil {
		t.Fatal(err)
	}
	a, err := Attempts(dir)
	if err != nil || len(a) != 100 || a[0].At.Unix() != 124 {
		t.Fatal(len(a), err)
	}
	os.Symlink(filepath.Join(dir, "history-test.json"), filepath.Join(dir, "history-other.json"))
	if _, err = Attempts(dir); err == nil {
		t.Fatal("read through symlink")
	}
}
