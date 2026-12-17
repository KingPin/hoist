package notify

import (
	"strings"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
)

type policy struct {
	channel                map[string]string
	failuresOnly, recovery bool
	cooldown               time.Duration
}

func parsePolicy(cfg map[string]string) (policy, error) {
	channels, err := config.NotifyPolicies(cfg["NOTIFY_POLICIES"])
	if err != nil {
		return policy{}, err
	}
	d, _ := time.ParseDuration(cfg["NOTIFY_COOLDOWN"])
	return policy{channels, config.True(cfg["NOTIFY_FAILURES_ONLY"]), config.True(cfg["NOTIFY_RECOVERY"]), d}, nil
}

func (p policy) allows(ch, status string) bool {
	mode := p.channel[ch]
	if mode == "off" {
		return false
	}
	if status == "update_failure" || status == "update_recovered" {
		return true
	}
	return mode == "all" || !p.failuresOnly && mode != "failures"
}

// Track failures per route so recovery can be reported even when the image did not change.
func (j *journal) enqueue(p policy, d destination, k string, e Event) bool {
	if e.Status == "" || p.channel[d.Channel] == "off" {
		return false
	}
	// A cleared Compose block is not a failed deployment or a recovery alert.
	// RC6 preflight blocks had an empty candidate and no reason in the hash.
	cleared := false
	if e.Status == "no_change" || e.Status == "update_success" || e.Status == "update_available" {
		if strings.HasPrefix(j.Last[k], "blocked:") || (j.Last[k] != "" && j.Last[k] == hash([]string{e.OldID, "", "update_blocked"})) {
			delete(j.Last, k)
			cleared = true
		}
	}
	changed := false
	switch e.Status {
	case "update_failure":
		if !j.Failed[k] {
			j.Failed[k] = true
			changed = true
		}
	case "update_success", "no_change":
		if j.Failed[k] {
			delete(j.Failed, k)
			delete(j.Last, k)
			changed = true
			if p.recovery {
				e.Status = "update_recovered"
			}
		}
	}
	if e.Status == "no_change" || !p.allows(d.Channel, e.Status) {
		return changed || cleared
	}
	fingerprint := hash([]string{e.OldID, e.NewID, e.Status})
	if e.Status == "update_blocked" || e.Status == "update_failure" {
		legacy := fingerprint
		fingerprint = hash([]string{e.OldID, e.NewID, e.Status, e.Failure, e.Recovery})
		if e.Status == "update_blocked" {
			fingerprint = "blocked:" + fingerprint
		}
		// Adopt the current reason once without replaying an existing RC6 alert.
		if j.Last[k] == legacy {
			j.Last[k] = fingerprint
			return true
		}
	}
	if j.Last[k] == fingerprint {
		return changed || cleared
	}
	// Do not suppress the first failure in a new incident or its recovery.
	now := time.Now().UTC()
	if !changed && p.cooldown > 0 && now.Before(j.Sent[k+e.Status].Add(p.cooldown)) {
		return changed || cleared
	}
	j.Last[k] = fingerprint
	j.Pending = append(j.Pending, pending{Event: e, Destination: k, Key: hash([]any{k, fingerprint, now}), Service: hash(e.Key), Channel: d.Channel})
	return true
}
