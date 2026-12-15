package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServiceDetails(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_GENERIC_WEBHOOK": "https://generic", "GLOBAL_SLACK_WEBHOOK": "https://slack", "GLOBAL_DISCORD_WEBHOOK": "https://discord", "HOIST_HOSTNAME": "node"}
	calls := 0
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		var data map[string]any
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(data)
		for _, v := range []string{"node", "home", "healthy", "1.2.3", "1.2.4", "https://github.com/example/app/releases"} {
			if !strings.Contains(string(raw), v) {
				t.Errorf("%s missing %q in %s", r.Host, v, raw)
			}
		}
		if r.Host == "generic" && (data["duration_ms"] != float64(1500) || data["replicas"] != float64(2) || data["rollback_available"] != true) {
			t.Error(data)
		}
		calls++
	})
	e := Event{Key: "app", Status: "update_success", Image: "ghcr.io/example/app:stable", Container: "app-1", Service: "app", Project: "home", Replicas: 2, Health: "healthy", OldVersion: "1.2.3", NewVersion: "1.2.4", Source: "https://github.com/example/app.git", Duration: 1500 * time.Millisecond, RollbackAvailable: true}
	if err := Deliver(context.Background(), cfg, []Event{e}); err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
}

func TestUnsafeReleaseLinks(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_GENERIC_WEBHOOK": "https://generic"}
	serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })
	for i, source := range []string{"https://user:secret@github.com/example/app", "https://github.com/example/app?secret=1", "https://github.com/example/secret", "https://github.com.evil/secret/app", "https://github.com/example/app/releases/tag/secret/../../"} {
		e := Event{Key: "app", Status: "update_success", Image: "ghcr.io/example/app", Source: source, ReleaseURL: source, NewID: string(rune('a' + i))}
		if err := Deliver(context.Background(), cfg, []Event{e}); err == nil {
			t.Fatal("expected failure")
		}
	}
	raw, err := os.ReadFile(filepath.Join(cfg["CACHE_LOCATION"], "delivery-v2.json"))
	if err != nil || strings.Contains(string(raw), "secret") {
		t.Fatal("journal contains unsafe link", err)
	}
}

func TestFailureReasonInServiceWebhooks(t *testing.T) {
	e := Event{Key: "app", Status: "update_blocked", Container: "app", Failure: "Compose configuration changed"}
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_GENERIC_WEBHOOK": "https://generic", "GLOBAL_SLACK_WEBHOOK": "https://slack"}
	var calls int
	serve(t, func(_ http.ResponseWriter, r *http.Request) {
		var got map[string]any
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if r.Host == "generic" && got["type"] != "rollup" {
			if got["failure"] != e.Failure {
				t.Fatal(got)
			}
		} else if !strings.Contains(fmt.Sprint(got), e.Failure) {
			t.Fatal(got)
		}
		calls++
	})
	for _, rollup := range []string{"false", "true"} {
		cfg["WEBHOOK_ROLLUP"] = rollup
		cfg["WEBHOOK_ROLLUP_CHANNELS"] = "generic,slack"
		e.Key = rollup
		if err := Deliver(context.Background(), cfg, []Event{e}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 4 {
		t.Fatal(calls)
	}
}

func TestDiscordAccountFooter(t *testing.T) {
	cfg := map[string]string{"HOIST_HOSTNAME": "node", "GLOBAL_DISCORD_WEBHOOK": "https://discord"}
	const base = "Powered by Hoist • node"
	want := base
	calls := 0
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Embeds []struct{ Footer struct{ Text string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if len(body.Embeds) != 1 || body.Embeds[0].Footer.Text != want {
			t.Errorf("want %q, got %+v", want, body)
		}
		calls++
	})
	ctx := context.Background()
	if _, err := Test(ctx, cfg, "discord"); err != nil {
		t.Fatal(err)
	}
	cfg["DISCORD_ACCOUNT"] = "media"
	want = base + " • media"
	if err := Release(ctx, cfg, "2.0.0", "2.1.0", "https://example.org", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	cfg["DISCORD_ACCOUNT"] = "auto"
	uid := fmt.Sprint(os.Geteuid())
	want = base + " • " + uid
	if u, err := user.LookupId(uid); err == nil && u.Username != "" {
		want = base + " • " + u.Username
	}
	cfg["CACHE_LOCATION"] = t.TempDir()
	cfg["WEBHOOK_ROLLUP"] = "true"
	cfg["WEBHOOK_ROLLUP_CHANNELS"] = "discord"
	if err := Deliver(ctx, cfg, []Event{{Key: "app", Status: "update_success"}}); err != nil || calls != 3 {
		t.Fatal(err, calls)
	}
}
