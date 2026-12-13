package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
func TestRollup(t *testing.T) {
	var n int
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		n++
		var data struct {
			Embeds []struct{ Description string }
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Error(err)
			return
		}
		d := data.Embeds[0].Description
		if !strings.Contains(d, " more") || len([]rune(d)) > 4096 {
			t.Errorf("unexpected description size %d", len(d))
		}
	})
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_DISCORD_WEBHOOK": "http://webhook", "WEBHOOK_ROLLUP": "true", "WEBHOOK_ROLLUP_CHANNELS": "discord"}
	var events []Event
	for i := 0; i < 80; i++ {
		events = append(events, Event{Key: string(rune('a' + i)), Container: strings.Repeat("界", 120), Status: "update_success", NewID: "id"})
	}
	if err := Deliver(context.Background(), cfg, events); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal(n)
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
