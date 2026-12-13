package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTestNotify(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_SLACK_WEBHOOK": "https://slack", "GLOBAL_GENERIC_WEBHOOK": "https://generic", "WEBHOOK_ROLLUP": "true"}
	var hosts []string
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		hosts = append(hosts, r.Host)
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "test") {
			t.Error("missing test marker", string(body))
		}
	})
	ctx := context.Background()
	if n, err := Test(ctx, cfg, "generic"); n != 1 || err != nil || hosts[0] != "generic" {
		t.Fatal(n, err)
	}
	if n, err := Test(ctx, cfg, "discord"); n != 0 || err == nil {
		t.Fatal("missing channel", n, err)
	}
	if n, err := Test(ctx, cfg, ""); n != 2 || err != nil || len(hosts) != 3 {
		t.Fatal(n, err, hosts)
	}
	if entries, _ := os.ReadDir(cfg["CACHE_LOCATION"]); len(entries) > 0 {
		t.Fatal(entries)
	}
}

func TestQueueCommands(t *testing.T) {
	dir := t.TempDir()
	cfg := map[string]string{"CACHE_LOCATION": dir, "GLOBAL_GENERIC_WEBHOOK": "https://generic/secret"}
	ctx := context.Background()
	var calls int
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(503)
		}
	})
	if q, err := Pending(dir); len(q) != 0 || err != nil {
		t.Fatal(q, err)
	}
	e := Event{Key: "key", Container: "app", Status: "update_success", NewID: "new", Labels: map[string]string{"token": "secret"}}
	if err := Deliver(ctx, cfg, []Event{e}); err == nil {
		t.Fatal("missing send failure")
	}
	q, err := Pending(dir)
	if err != nil || len(q) != 1 || q[0].Container != "app" || q[0].Channel != "generic" || q[0].NewID != "new" || q[0].Status != "update_success" {
		t.Fatal(q, err)
	}
	raw, _ := json.Marshal(q)
	if strings.Contains(string(raw), "secret") {
		t.Fatal("exposed credentials")
	}
	e.NewID = "other"
	if n, err := Retry(ctx, cfg, []Event{e}); err != nil || n != 1 || calls != 2 {
		t.Fatal(n, calls, err)
	}
	if n, err := Retry(ctx, cfg, []Event{e}); err != nil || n != 0 || calls != 2 {
		t.Fatal(n, calls, err)
	}
	digs, err := Digests(dir)
	if err != nil || DigestFor(digs, "key") != "new" {
		t.Fatal(digs, err)
	}
	if q, err := Pending(dir); len(q) != 0 || err != nil {
		t.Fatal(q, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "delivery-v2.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Pending(dir); err == nil {
		t.Fatal("accepted malformed journal")
	}
}
