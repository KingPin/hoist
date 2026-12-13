package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func serve(t *testing.T, handler http.HandlerFunc) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		handler(w, r)
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return w.Result(), nil
	})
}
func TestDelivery(t *testing.T) {
	var slack, generic int
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slack" {
			slack++
			return
		}
		generic++
		var data map[string]string
		if json.NewDecoder(r.Body).Decode(&data) != nil || data["type"] != "update_success" || data["new_image_id"] != "abc" {
			t.Errorf("payload %v", data)
		}
		if generic == 1 {
			w.WriteHeader(503)
		}
	})
	dir := t.TempDir()
	cfg := map[string]string{"CACHE_LOCATION": dir, "GLOBAL_GENERIC_WEBHOOK": "http://webhook" + "/secret", "GLOBAL_SLACK_WEBHOOK": "http://webhook" + "/slack"}
	e := Event{Key: "x", Container: "test", Status: "update_success", NewID: "sha256:abc"}
	send := func() error { return Deliver(context.Background(), cfg, []Event{e}) }
	if err := send(); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unexpected %v", err)
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		raw, _ := os.ReadFile(filepath.Join(dir, f.Name()))
		if strings.Contains(string(raw), "http://webhook") {
			t.Fatal("saved URL")
		}
	}
	e.Status = ""
	if n, err := DeliverCount(context.Background(), cfg, []Event{e}); err != nil || n != 1 || Cached(cfg, e) != "sha256:abc" {
		t.Fatal(n, err, Cached(cfg, e))
	}
	e.Status = "update_success"
	if n, err := DeliverCount(context.Background(), cfg, []Event{e}); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if generic != 2 || slack != 1 {
		t.Fatalf("generic %d slack %d", generic, slack)
	}
}
func TestRollupPartialRetry(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_DISCORD_WEBHOOK": "http://webhook", "WEBHOOK_ROLLUP": "true", "WEBHOOK_ROLLUP_CHANNELS": "discord"}
	var events []Event
	for i := range 80 {
		name := fmt.Sprintf("test-%03d-%s", i, strings.Repeat("🌍", 120))
		events = append(events, Event{Key: name, Container: name, Status: "update_success", OldVersion: "v1", NewVersion: "v2", NewID: "sha256:id"})
	}
	var calls, accepted int
	var sent strings.Builder
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		var data struct {
			Embeds []struct{ Title, Description string }
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil || len(data.Embeds) != 1 {
			t.Fatal(err)
		}
		embed := data.Embeds[0]
		body := embed.Description
		if strings.Contains(body, " more") || strings.Contains(body, "Hoist run summary") || !strings.Contains(body, "Updated") || !strings.Contains(body, "v1") || !strings.Contains(body, "v2") || len(utf16.Encode([]rune(body))) > 4096 || strings.Contains(embed.Title, "Queued") != (calls > 2) {
			t.Fatal(embed.Title, len(body))
		}
		if calls == 2 {
			w.WriteHeader(503)
			return
		}
		accepted += strings.Count(body, "test-")
		sent.WriteString(body)
	})
	ctx := context.Background()
	result, err := DeliverReport(ctx, cfg, events)
	if err == nil || calls != 2 || result.Failed == 0 || result.Delivered != accepted || result.Pending != len(events)-accepted || result.Pending <= result.Failed {
		t.Fatal(result, err, calls)
	}
	q, err := Pending(cfg["CACHE_LOCATION"])
	if err != nil || len(q) != result.Pending || q[0].Container != events[accepted].Container {
		t.Fatal(len(q), err)
	}
	result, err = RetryReport(ctx, cfg, events)
	if err != nil || result.Pending != 0 || accepted != len(events) {
		t.Fatal(result, err, accepted)
	}
	for _, e := range events {
		if strings.Count(sent.String(), e.Container) != 1 {
			t.Fatal("omitted or repeated event", e.Container)
		}
	}
}

func TestDiscordRollupLegacyEvents(t *testing.T) {
	batch := []pending{{queued: true, Event: Event{Container: "app", Status: "update_failure", OldID: "sha256:aaa"}}, {Event: Event{Container: "worker", Status: "update_success", NewID: "sha256:bbb"}}, {Event: Event{Container: "web", Status: "update_blocked", Failure: "Compose image mismatch"}}, {Event: Event{Container: "app", Status: "update_failure", Failure: "Health check failed"}}}
	pages := discordPages(batch)
	if len(pages) != 2 || len(pages[0]) != 1 || len(pages[1]) != 3 {
		t.Fatal(pages)
	}
	old, _ := discordSummary(pages[0])
	if strings.Contains(old, "→") || !strings.Contains(old, "aaa") {
		t.Fatal(old)
	}
	body, color := discordSummary(pages[1])
	for _, want := range []string{"Updated (1)", "Failed (1)", "Blocked (1)", "Compose image mismatch", "Health check failed", "bbb"} {
		if !strings.Contains(body, want) || color != 15158332 {
			t.Fatal(body, color)
		}
	}
}

func TestPing(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/", 302)
		case "/fail":
			<-r.Context().Done()
		case "/":
			io.WriteString(w, "ok")
		}
	})
	cfg := map[string]string{"HEALTHCHECKS_PING_URL": "http://webhook"}
	if Ping(context.Background(), cfg, "") != nil || Ping(context.Background(), cfg, "start") == nil {
		t.Fatal("redirect")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond*50)
	defer cancel()
	if Ping(ctx, cfg, "fail") == nil {
		t.Fatal("timeout")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestChannels(t *testing.T) {
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	seen := map[string]bool{}
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		seen[r.Host] = true
		if r.Host == "matrix" && (r.Method != "PUT" || r.Header.Get("Authorization") != "Bearer secret") {
			t.Error("matrix")
		}
		if r.Host == "ntfy" && r.Header.Get("Authorization") != "" {
			t.Error("global bearer disclosed")
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_NTFY_TOKEN": "sensitive"}
	e := Event{Key: "x", Status: "update_success", Labels: map[string]string{"matrix.homeserver": "https://matrix", "matrix.room_id": "room", "matrix.token": "secret", "telegram.bot_token": "t", "telegram.chat_id": "c", "ntfy.url": "https://ntfy", "teams.webhook": "https://teams", "gotify.url": "https://gotify", "script.notify": "/bin/false"}}
	if err := Deliver(context.Background(), cfg, []Event{e}); err == nil || !strings.Contains(err.Error(), "hook") {
		t.Fatalf("hook: %v", err)
	}
	if len(seen) != 5 {
		t.Fatal(seen)
	}
}

func TestDiscordQueuedIncidentOrder(t *testing.T) {
	batch := []pending{
		{queued: true, Event: Event{Container: "web", Status: "update_failure", Failure: "Unhealthy", Recovery: "rolled_back"}},
		{queued: true, Event: Event{Container: "web", Status: "update_recovered"}},
		{queued: true, Event: Event{Container: "web", Status: "update_failure", Failure: "Unhealthy", Recovery: "rollback_failed"}},
	}
	pages := discordPages(batch)
	if len(pages) != 3 {
		t.Fatal(pages)
	}
	for i, want := range []string{"rolled back", "Recovered", "rollback failed"} {
		body, _ := discordSummary(pages[i])
		if !strings.Contains(body, want) {
			t.Fatal(body)
		}
	}
}
