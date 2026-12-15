package notify

import (
	"fmt"
	"os"
	"os/user"
	"strconv"
	"strings"
	"unicode/utf16"
)

func discordFooter(host, account string) string {
	if account == "auto" {
		account = strconv.Itoa(os.Geteuid())
		if u, err := user.LookupId(account); err == nil && u.Username != "" {
			account = u.Username
		}
	}
	footer := "Powered by Hoist"
	for _, part := range []string{host, account} {
		if part != "" {
			footer += " • " + clip(part, 128)
		}
	}
	return footer
}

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

// Partition in journal order before grouping the lines in each message.
// Queued events and current events get separate headings and acknowledgements.
func discordPages(batch []pending) [][]pending {
	var pages [][]pending
	for len(batch) > 0 {
		// Reserve room for the fixed set of status headings and their counts.
		left := 4096 - 320
		n := 0
		seen := map[string]bool{}
		for _, p := range batch {
			// Grouping by outcome must preserve successive events for one service.
			label := discordLabel(p.Event)
			if p.queued != batch[0].queued || seen[label] {
				break
			}
			seen[label] = true
			line := discordLine(p.Event)
			for _, r := range line {
				left -= utf16.RuneLen(r)
			}
			if left < 0 {
				break
			}
			n++
		}
		pages = append(pages, batch[:n])
		batch = batch[n:]
	}
	return pages
}

func discordLabel(e Event) string {
	if e.Project != "" && e.Service != "" {
		return e.Project + "/" + e.Service
	}
	return e.Container
}

func discordLine(e Event) string {
	line := "\n• " + discordValue(discordLabel(e))
	if e.Failure != "" {
		line += " — " + discordValue(e.Failure)
	} else if change := discordChange(e); change != "" {
		line += " · " + change
	}
	if e.Recovery != "" {
		line += " · " + discordValue(strings.ReplaceAll(e.Recovery, "_", " "))
	}
	return line
}

func discordSummary(batch []pending) (string, int) {
	var order []string
	groups := map[string][]string{}
	color := 3066993
	for _, p := range batch {
		status := discordStatus(p.Event.Status)
		if groups[status] == nil {
			order = append(order, status)
		}
		groups[status] = append(groups[status], discordLine(p.Event))
		switch p.Event.Status {
		case "update_failure":
			color = 15158332
		case "update_blocked", "update_aborted":
			if color != 15158332 {
				color = 15105570
			}
		}
	}
	var sections []string
	for _, status := range order {
		sections = append(sections, fmt.Sprintf("**%s (%d)**%s", status, len(groups[status]), strings.Join(groups[status], "")))
	}
	return strings.Join(sections, "\n\n"), color
}
