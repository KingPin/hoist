package notify

import (
	"context"
	"net/http"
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
	if err == nil || got.Pending != 1 || got.Delivered != 1 || got.Notified != 0 {
		t.Fatal(got, err)
	}
	got, err = RetryReport(context.Background(), cfg, events)
	if err != nil || got.Pending != 0 || got.Delivered != 1 || got.Notified != 1 || calls != 3 {
		t.Fatal(got, err, calls)
	}
}
