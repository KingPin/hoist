package engine

import (
	"errors"
	"testing"
)

func TestNotificationReason(t *testing.T) {
	for _, tc := range []struct {
		status    Outcome
		raw, want string
	}{
		{Blocked, "Compose image mismatch (tracked private/repo)", "Compose image differs from the tracked image"},
		{Blocked, "service absent from resolved Compose configuration", "Service missing from Compose configuration"},
		{UpdateFailed, "update hook: /secret", "Update hook failed validation or execution"},
		{UpdateFailed, "https://example.invalid/secret", "Update failed. Check hoist --history"},
		{Updated, "", ""},
	} {
		r := Result{PlanEntry: PlanEntry{Selected: []string{"web"}, Notify: true, Status: tc.status, Err: errors.New(tc.raw)}}
		if got := r.Event().Failure; got != tc.want {
			t.Errorf("unexpected public reason %q", got)
		}
	}
}
