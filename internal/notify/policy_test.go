package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
)

func TestNotifyPolicies(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "NOTIFY_FAILURES_ONLY": "true", "NOTIFY_RECOVERY": "true", "NOTIFY_POLICIES": "slack:all, teams:off", "GLOBAL_SLACK_WEBHOOK": "https://slack", "GLOBAL_GENERIC_WEBHOOK": "https://generic", "GLOBAL_TEAMS_WEBHOOK": "https://teams"}
	counts := map[string]int{}
	var statuses []string
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		counts[r.Host]++
		if r.Host == "generic" {
			var event struct{ Type string }
			if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
				t.Fatal(err)
			}
			statuses = append(statuses, event.Type)
		}
	})
	for _, s := range []string{"update_available", "update_failure", "update_failure", "", "no_change", "no_change", "update_failure", "update_success"} {
		e := Event{Key: "app", Status: s, NewID: "foo"}
		if err := Deliver(context.Background(), cfg, []Event{e}); err != nil {
			t.Fatal(err)
		}
	}
	if counts["teams"] != 0 || counts["slack"] != 5 || !slices.Equal(statuses, []string{"update_failure", "update_recovered", "update_failure", "update_recovered"}) {
		t.Fatal(counts, statuses)
	}
}

func TestNotificationCooldown(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "NOTIFY_COOLDOWN": "1h", "GLOBAL_GENERIC_WEBHOOK": "https://generic"}
	var calls int
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(503)
		}
	})
	e := Event{Key: "app", NewID: "one", Status: "update_available"}
	ctx := context.Background()
	if err := Deliver(ctx, cfg, []Event{e}); err == nil {
		t.Fatal("send should fail")
	}
	cfg["NOTIFY_POLICIES"] = "generic:off"
	if n, _ := Retry(ctx, cfg, []Event{e}); n != 0 || calls != 1 {
		t.Fatal("disabled route sent", calls)
	}
	cfg["NOTIFY_POLICIES"] = ""
	if _, err := Retry(ctx, cfg, []Event{e}); err != nil || calls != 2 {
		t.Fatal(calls, err)
	}
	e.NewID = "two"
	if err := Deliver(ctx, cfg, []Event{e}); err != nil || calls != 2 {
		t.Fatal(calls, err)
	}
	e.Status = "update_failure"
	if err := Deliver(ctx, cfg, []Event{e}); err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
}

func TestFailedRouteDeliversInOrder(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "NOTIFY_RECOVERY": "true", "GLOBAL_GENERIC_WEBHOOK": "https://generic"}
	var calls []string
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		var event struct{ Type string }
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, event.Type)
		if len(calls) <= 2 {
			w.WriteHeader(502)
		}
	})
	e := Event{Key: "app", NewID: "one", Status: "update_failure"}
	ctx := context.Background()
	if err := Deliver(ctx, cfg, []Event{e}); err == nil {
		t.Fatal("expected failure")
	}
	e.Status = "no_change"
	if err := Deliver(ctx, cfg, []Event{e}); err == nil {
		t.Fatal("expected second failure")
	}
	if _, err := Retry(ctx, cfg, []Event{e}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{"update_failure", "update_failure", "update_failure", "update_recovered"}) {
		t.Fatal(calls)
	}
}

func TestChannelSummary(t *testing.T) {
	cfg := map[string]string{"GLOBAL_SLACK_WEBHOOK": "secret", "GLOBAL_GENERIC_WEBHOOK": "secret", "GLOBAL_MATRIX_HOMESERVER": "incomplete", "NOTIFY_POLICIES": "slack:off, generic:failures"}
	got := Channels(cfg, map[string]string{"ntfy.url": "private", "script.notify": "private"})
	if !slices.Equal(got, []string{"generic (failures)", "ntfy", "script"}) {
		t.Fatal(got)
	}
}
