package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"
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

func TestBlockedAlertLifecycle(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "NOTIFY_RECOVERY": "true", "GLOBAL_GENERIC_WEBHOOK": "https://generic"}
	serve(t, func(w http.ResponseWriter, r *http.Request) {})
	e := Event{Key: "app", OldID: "same"}
	for _, step := range []struct {
		status, reason string
		delivered      int
	}{
		{"update_blocked", "Compose configuration changed", 1},
		{"update_blocked", "Compose configuration changed", 0},
		{"update_blocked", "Service missing", 1},
		{"", "", 0},
		{"update_blocked", "Service missing", 0},
		{"no_change", "", 0},
		{"update_blocked", "Service missing", 1},
		{"update_failure", "Image pull failed", 1},
		{"update_failure", "Operation timed out", 1},
		{"update_failure", "Operation timed out", 0},
		{"no_change", "", 1},
	} {
		e.Status, e.Failure = step.status, step.reason
		r, err := DeliverReport(context.Background(), cfg, []Event{e})
		if err != nil || r.Delivered != step.delivered || r.Pending != 0 {
			t.Fatalf("%+v: %+v %v", step, r, err)
		}
	}
}

func TestLegacyBlockedAlertUpgrade(t *testing.T) {
	e := Event{Status: "update_blocked", OldID: "same", Failure: "Compose configuration changed"}
	j := journal{Last: map[string]string{"route": hash([]string{e.OldID, e.NewID, e.Status})}}
	if !j.enqueue(policy{}, destination{}, "route", e) || len(j.Pending) != 0 {
		t.Fatal("expected silent fingerprint migration")
	}
	if j.enqueue(policy{}, destination{}, "route", e) {
		t.Fatal("repeated alert")
	}
	e.Failure = "Service missing"
	if !j.enqueue(policy{}, destination{}, "route", e) || len(j.Pending) != 1 {
		t.Fatal("missed change after migration")
	}
}

func TestBlockClearsAcrossCooldownAndLegacyUpgrade(t *testing.T) {
	e := Event{Status: "update_blocked", OldID: "same", Failure: "Compose configuration changed"}
	j := journal{Last: map[string]string{"route": hash([]string{e.OldID, "", e.Status})}, Sent: map[string]time.Time{"routeupdate_blocked": time.Now()}}
	p := policy{cooldown: time.Hour}
	if !j.enqueue(p, destination{}, "route", Event{OldID: e.OldID, Status: "no_change"}) || len(j.Last) != 0 {
		t.Fatal("stale RC6 block")
	}
	if j.enqueue(p, destination{}, "route", e) || len(j.Pending) != 0 {
		t.Fatal("ignored cooldown")
	}
	if !j.enqueue(policy{}, destination{}, "route", e) || len(j.Pending) != 1 {
		t.Fatal("block suppressed after cooldown")
	}
}
