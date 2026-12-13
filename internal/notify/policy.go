package notify

import (
	"time"

	"github.com/KingPin/hoist/internal/config"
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
		return changed
	}
	fingerprint := hash([]string{e.OldID, e.NewID, e.Status})
	if j.Last[k] == fingerprint {
		return changed
	}
	// Do not suppress the first failure in a new incident or its recovery.
	now := time.Now().UTC()
	if !changed && p.cooldown > 0 && now.Before(j.Sent[k+e.Status].Add(p.cooldown)) {
		return changed
	}
	j.Last[k] = fingerprint
	j.Pending = append(j.Pending, pending{Event: e, Destination: k, Key: hash([]any{k, fingerprint, now}), Service: hash(e.Key), Channel: d.Channel})
	return true
}
