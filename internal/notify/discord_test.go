package notify

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDiscordFleetThrottle(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_DISCORD_WEBHOOK": "https://discord/secret"}
	var events []Event
	for i := range 120 {
		key := fmt.Sprint(i)
		events = append(events, Event{Key: key, Container: key, Status: "update_success", NewID: "id"})
	}
	var calls int
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(429)
			return
		}
	})
	got, err := DeliverReport(context.Background(), cfg, events)
	if err == nil || strings.Contains(err.Error(), "secret") || calls != 1 || !slices.Equal(got.RateLimited, []string{"discord"}) || got.Pending != len(events) || got.Delivered != 0 {
		t.Fatal(got, err, calls)
	}
	cfg["WEBHOOK_ROLLUP"] = "true"
	cfg["WEBHOOK_ROLLUP_CHANNELS"] = "discord"
	got, err = RetryReport(context.Background(), cfg, events)
	if err != nil || calls != 2 || got.Pending != 0 || got.Delivered != len(events) || got.Notified != len(events) {
		t.Fatal(got, err, calls)
	}
}
func TestDiscordRetryAndPacing(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_DISCORD_WEBHOOK": "https://discord"}
	events := []Event{{Key: "a", Status: "update_success"}, {Key: "b", Status: "update_success"}}
	var calls int
	var next time.Time
	var first string
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if time.Now().Before(next) {
			t.Fatal("sent too early")
		}
		body, _ := io.ReadAll(r.Body)
		switch calls {
		case 1:
			first = string(body)
			next = time.Now().Add(10 * time.Millisecond)
			w.WriteHeader(429)
			io.WriteString(w, `{"retry_after":0.01}`)
		case 2:
			if string(body) != first {
				t.Fatal("retry body changed")
			}
			next = time.Now().Add(10 * time.Millisecond)
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset-After", "0.01")
		}
	})
	got, err := DeliverReport(context.Background(), cfg, events)
	if err != nil || calls != 3 || got.Pending != 0 || got.Delivered != 2 || !slices.Equal(got.RateLimited, []string{"discord"}) {
		t.Fatal(got, err, calls)
	}
}

func TestDiscordGlobalLimitAndRetryCap(t *testing.T) {
	for _, global := range []bool{false, true} {
		cfg := map[string]string{"CACHE_LOCATION": t.TempDir()}
		var events []Event
		for _, host := range []string{"a", "b"} {
			events = append(events, Event{Key: host, Status: "update_success", Labels: map[string]string{"discord.webhook": "https://" + host}})
		}
		var calls int
		serve(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Host == "a" {
				if global {
					w.WriteHeader(429)
					io.WriteString(w, `{"retry_after":123,"global":true}`)
					return
				}
				w.Header().Set("Retry-After", "0.001")
				w.WriteHeader(429)
			}
		})
		got, err := DeliverReport(context.Background(), cfg, events)
		if err == nil || strings.Count(err.Error(), "discord:") != 1 {
			t.Fatal(err)
		}
		if global && (calls != 1 || got.Pending != 2) || !global && (calls != 4 || got.Pending != 1 || got.Delivered != 1) {
			t.Fatal(global, got, calls)
		}
	}
}

func TestDiscordCancelWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l := discordLimits{next: map[string]time.Time{"a": time.Now().Add(time.Second)}, budget: 5 * time.Second}
	_, err := l.do(ctx, "a", func() (*http.Response, error) { t.Fatal("sent"); return nil, nil })
	if err != context.Canceled {
		t.Fatal(err)
	}
}

func TestLongGlobalDelay(t *testing.T) {
	resp := &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"120"}}, Body: io.NopCloser(strings.NewReader(`{"global":true}`))}
	if wait, global := discordDelay(resp, 0); !global || wait != 120*time.Second {
		t.Fatal(wait, global)
	}
}

func TestDiscordFailureAndQueuedDelivery(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_DISCORD_WEBHOOK": "https://discord"}
	events := []Event{{Key: "app", Container: "app", Image: "app:latest", Status: "update_failure", OldVersion: "1.2.3", Failure: "Image pull failed"}}
	calls := 0
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		msg := string(body)
		for _, want := range []string{"Failed", "Image pull failed", "1.2.3"} {
			if !strings.Contains(msg, want) {
				t.Fatal(msg)
			}
		}
		if strings.Contains(msg, "→") || strings.Contains(msg, "update_failure") || strings.Contains(msg, "Queued") != (calls == 2) {
			t.Fatal(msg)
		}
		if calls == 1 {
			w.WriteHeader(503)
		}
	})
	if err := Deliver(context.Background(), cfg, events); err == nil {
		t.Fatal("expected failure")
	}
	if n, err := Retry(context.Background(), cfg, events); err != nil || n != 1 || calls != 2 {
		t.Fatal(n, err, calls)
	}
}
