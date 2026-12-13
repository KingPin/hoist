package notify

import "strings"

func discordStatus(status string) string {
	switch status {
	case "update_success":
		return "Updated"
	case "update_failure":
		return "Failed"
	case "update_recovered":
		return "Recovered"
	case "update_blocked":
		return "Blocked"
	case "update_aborted":
		return "Group aborted"
	case "update_available":
		return "Update available"
	case "manual_rollback":
		return "Rolled back"
	case "notification_test":
		return "Notification test"
	default:
		return "Service event"
	}
}

// Avoid letting image metadata introduce new lines or close inline code.
func discordValue(s string) string {
	s = strings.ReplaceAll(strings.Join(strings.Fields(s), " "), "`", "'")
	if s == "" {
		return "—"
	}
	return "`" + clip(s, 256) + "`"
}

func discordChange(e Event) string {
	old, next := e.OldVersion, e.NewVersion
	if old == next && e.OldID != e.NewID {
		old, next = "", ""
	}
	if old == "" {
		old = clip(id(e.OldID), 12)
	}
	if next == "" {
		next = clip(id(e.NewID), 12)
	}
	switch {
	case old == "" && next == "":
		return ""
	case old == "":
		return discordValue(next)
	case next == "" || old == next:
		return discordValue(old)
	default:
		return discordValue(old) + " → " + discordValue(next)
	}
}
