package notify

import (
	"context"
	"net/http"
	"strconv"
	"testing"
)

func TestReportCountsEventsAndCompletedServices(t *testing.T) {
	cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_SLACK_WEBHOOK": "https://slack", "GLOBAL_DISCORD_WEBHOOK": "https://discord"}
	events := []Event{{Key: "app", Status: "update_success", NewID: "id"}}
	var calls int
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Host == "discord" && calls <= 2 {
			w.WriteHeader(503)
		}
	})
	got, err := DeliverReport(context.Background(), cfg, events)
	if err == nil || got.Pending != 1 || got.Failed != 1 || got.Delivered != 1 || got.Notified != 0 {
		t.Fatal(got, err)
	}
	got, err = RetryReport(context.Background(), cfg, events)
	if err != nil || got.Pending != 0 || got.Failed != 0 || got.Delivered != 1 || got.Notified != 1 || calls != 3 {
		t.Fatal(got, err, calls)
	}
}

func TestRetryAcrossRollupChange(t *testing.T) {
	for _, rollup := range []bool{false, true} {
		cfg := map[string]string{"CACHE_LOCATION": t.TempDir(), "GLOBAL_DISCORD_WEBHOOK": "https://discord", "WEBHOOK_ROLLUP_CHANNELS": "discord", "WEBHOOK_ROLLUP": strconv.FormatBool(rollup)}
		var calls int
		serve(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Host != "discord" {
				t.Fatal("rerouted message")
			}
			if calls == 1 {
				w.WriteHeader(503)
			}
		})
		events := []Event{{Key: "app", Status: "update_success", NewID: "id"}}
		ctx := context.Background()
		if err := Deliver(ctx, cfg, events); err == nil {
			t.Fatal("expected failed message")
		}
		cfg["WEBHOOK_ROLLUP"] = strconv.FormatBool(!rollup)
		cfg["GLOBAL_DISCORD_WEBHOOK"] = "https://replacement"
		if got, err := RetryReport(ctx, cfg, events); err == nil || got.Pending != 1 || calls != 1 {
			t.Fatal(got, err)
		}
		cfg["GLOBAL_DISCORD_WEBHOOK"] = "https://discord"
		if got, err := DeliverReport(ctx, cfg, events); err != nil || got.Pending != 0 || got.Failed != 0 || got.Delivered != 1 || calls != 2 {
			t.Fatal(got, err, calls)
		}
		if got, err := RetryReport(ctx, cfg, events); err != nil || got.Delivered != 0 || calls != 2 {
			t.Fatal(got, err, calls)
		}
	}
}

func TestReadOnlyQueueMatching(t *testing.T) {
	cfg := map[string]string{"GLOBAL_DISCORD_WEBHOOK": "https://discord", "WEBHOOK_ROLLUP": "true", "WEBHOOK_ROLLUP_CHANNELS": "discord"}
	key := hash([]string{"app", hash(destination{Channel: "discord", Endpoint: "https://discord"})})
	items := []PendingInfo{{destination: key, Status: "update_success"}, {destination: "other"}}
	for mode, want := range map[string]string{"all": "matched (rollup)", "failures": "disabled"} {
		cfg["NOTIFY_POLICIES"] = "discord:" + mode
		if err := ResolvePending(cfg, []Event{{Key: "app"}}, items); err != nil || items[0].Route != want || items[1].Route != "unavailable" {
			t.Fatal(err, items)
		}
	}
}
