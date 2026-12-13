package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

// One budget across all services in a delivery pass, including retries.
// Endpoints stay in memory and never appear in errors or the journal.
type discordLimits struct {
	next    map[string]time.Time
	budget  time.Duration
	limited bool
}

var errLimited = errors.New("rate limited, delivery deferred")

func discordDelay(resp *http.Response, attempt int) (time.Duration, bool) {
	h := resp.Header
	delay, _ := strconv.ParseFloat(h.Get("X-RateLimit-Reset-After"), 64)
	global := false
	if resp.StatusCode == 429 {
		var data struct {
			Retry  float64 `json:"retry_after"`
			Global bool    `json:"global"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&data)
		global = data.Global || h.Get("X-RateLimit-Global") == "true" || h.Get("X-RateLimit-Scope") == "global"
		seconds, _ := strconv.ParseFloat(h.Get("Retry-After"), 64)
		if d := max(seconds, data.Retry); d > 0 {
			delay = d
		}
	}
	if !(delay > 0) {
		return time.Second << attempt, global
	}
	// Never wrap an excessive delay into an immediate retry.
	if delay >= float64(time.Duration(1<<63-1))/float64(time.Second) {
		return time.Duration(1<<63 - 1), global
	}
	return max(time.Millisecond, time.Duration(delay*float64(time.Second))), global
}

func (l *discordLimits) do(ctx context.Context, endpoint string, send func() (*http.Response, error)) (*http.Response, error) {
	if l == nil {
		return send()
	}
	if l.next == nil {
		l.next = map[string]time.Time{}
		l.budget = 30 * time.Second
	}
	for attempt := 0; ; attempt++ {
		delay := max(time.Until(l.next[endpoint]), time.Until(l.next[""]))
		if delay > l.budget {
			l.limited = true
			return nil, errLimited
		}
		if delay > 0 {
			l.budget -= delay
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		resp, err := send()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 429 && resp.Header.Get("X-RateLimit-Remaining") != "0" {
			return resp, nil
		}
		wait, global := discordDelay(resp, attempt)
		key := endpoint
		if global {
			key = ""
		}
		l.next[key] = time.Now().Add(wait)
		if resp.StatusCode != 429 {
			return resp, nil
		}
		resp.Body.Close()
		l.limited = true
		if attempt >= 2 || wait > l.budget {
			return nil, errLimited
		}
	}
}
