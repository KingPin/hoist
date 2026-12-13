package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestUpdate(t *testing.T) {
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	count, notifications, downloads := 0, 0, 0
	checksum := "bad"
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		body := ""
		switch {
		case r.Host == "api.github.com":
			count++
			body = `{"tag_name":"v2.1.0"}`
		case r.Host == "notify":
			notifications++
		case strings.HasSuffix(r.URL.Path, ".sha256"):
			body = checksum
		default:
			downloads++
			body = "fake"
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	dir := t.TempDir()
	bin := filepath.Join(dir, "hoist")
	if err := os.WriteFile(bin, []byte("original"), 0755); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]string{"CACHE_LOCATION": dir, "UPDATE_CHECK": "notify", "GLOBAL_GENERIC_WEBHOOK": "https://notify"}
	run := func(refresh bool) error { return check(context.Background(), cfg, "2.0.0", false, false, refresh, bin) }
	for _, refresh := range []bool{false, false, true} {
		if err := run(refresh); err != nil {
			t.Fatal(err)
		}
	}
	if count != 2 || notifications != 1 || downloads != 0 {
		t.Fatal(count, notifications, downloads)
	}
	cfg["UPDATE_CHECK_CACHE_TTL"] = "0"
	if err := run(false); err != nil || count != 3 || notifications != 1 {
		t.Fatal(err, count, notifications)
	}
	cfg["UPDATE_CHECK"] = "update"
	if err := run(false); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal(err)
	}
	checksum = fmt.Sprintf("%x", sha256.Sum256([]byte("fake")))
	if err := run(false); err == nil || !strings.Contains(err.Error(), "target") {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(bin)
	if string(raw) != "original" {
		t.Fatal("replaced on failure")
	}
}

func TestInstallCandidate(t *testing.T) {
	dir := t.TempDir()
	asset := filepath.Join(dir, "candidate")
	cmd := exec.Command("go", "build", "-o", asset, "../../cmd/hoist")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	data, err := os.ReadFile(asset)
	if err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		body := data
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			body = []byte(fmt.Sprintf("%x", sha256.Sum256(data)))
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	bin := filepath.Join(dir, "hoist")
	if err := os.WriteFile(bin, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := install(context.Background(), bin, "99.0.0"); err == nil {
		t.Fatal("accepted mismatched release version")
	}
	if b, _ := os.ReadFile(bin); string(b) != "old" {
		t.Fatal("overwrote working binary")
	}
	out, err := exec.Command(asset, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	version := strings.TrimPrefix(strings.TrimSpace(string(out)), "hoist v")
	if err := install(context.Background(), bin, version); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(bin); err != nil || !bytes.Equal(b, data) {
		t.Fatal("verified executable missing")
	}
}
