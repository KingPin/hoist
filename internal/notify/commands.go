package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Test probes global webhooks only. Never enqueue tests or execute hook labels.
func Test(ctx context.Context, cfg map[string]string, channel string) (int, error) {
	e := Event{Status: "notification_test", Container: "Hoist", Image: "test notification"}
	count := 0
	var errs []error
	for _, d := range destinations(cfg, nil) {
		if channel != "" && d.Channel != channel {
			continue
		}
		d.Rollup = false
		if err := send(ctx, cfg, d, []pending{{Event: e, Key: time.Now().UTC().Format(time.RFC3339Nano)}}, &discordLimits{}); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", d.Channel, err))
		} else {
			count++
		}
	}
	if count == 0 && len(errs) == 0 {
		return 0, errors.New("no matching global notification destination configured")
	}
	return count, errors.Join(errs...)
}

func readJournal(dir string) (journal, error) {
	path := filepath.Join(dir, "delivery-v2.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return journal{}, nil
	}
	if err != nil {
		return journal{}, err
	}
	if !info.Mode().IsRegular() {
		return journal{}, errors.New("expected a regular delivery journal")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return journal{}, err
	}
	var j journal
	if json.Unmarshal(data, &j) != nil {
		return journal{}, errors.New("invalid delivery journal")
	}
	return j, nil
}

func Digests(dir string) (map[string]string, error) {
	j, err := readJournal(dir)
	return j.Digest, err
}

func DigestFor(digests map[string]string, key string) string { return digests[hash(key)] }

type PendingInfo struct {
	Route       string `json:"route,omitempty"`
	destination string
	Container   string `json:"container"`
	Channel     string `json:"channel"`
	Status      string `json:"status"`
	NewID       string `json:"new_id"`
}

func Pending(dir string) ([]PendingInfo, error) {
	j, err := readJournal(dir)
	if err != nil {
		return nil, err
	}
	out := make([]PendingInfo, 0, len(j.Pending))
	for _, p := range j.Pending {
		channel := p.Channel
		if channel == "" {
			channel = "unknown"
		}
		out = append(out, PendingInfo{destination: p.Destination, Container: p.Event.Container, Channel: channel, Status: p.Event.Status, NewID: p.Event.NewID})
	}
	return out, nil
}

// Retry uses current routes to resolve saved destinations without adding new events.
func Retry(ctx context.Context, cfg map[string]string, events []Event) (int, error) {
	report, err := RetryReport(ctx, cfg, events)
	return report.Notified, err
}

func RetryReport(ctx context.Context, cfg map[string]string, events []Event) (Report, error) {
	routes := make([]Event, len(events))
	for i, e := range events {
		routes[i] = Event{Key: e.Key, Labels: e.Labels}
	}
	return DeliverReport(ctx, cfg, routes)
}

// ResolvePending checks saved fingerprints locally without contacting recipients.
func ResolvePending(cfg map[string]string, events []Event, entries []PendingInfo) error {
	p, err := parsePolicy(cfg)
	if err != nil {
		return err
	}
	routes := map[string]destination{}
	for _, e := range events {
		for _, d := range destinations(cfg, e.Labels) {
			k, other := routeKeys(e.Key, d)
			routes[k], routes[other] = d, d
		}
	}
	for i, e := range entries {
		d, ok := routes[e.destination]
		switch {
		case !ok:
			entries[i].Route = "unavailable"
		case !p.allows(d.Channel, e.Status):
			entries[i].Route = "disabled"
		case d.Rollup:
			entries[i].Route = "matched (rollup)"
		default:
			entries[i].Route = "matched"
		}
	}
	return nil
}
