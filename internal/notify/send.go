// Package notify delivers container changes without storing webhook credentials.
package notify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

type Event struct {
	Failure                                                                                                    string `json:"failure,omitempty"`
	Project, Health, Recovery, ReleaseURL                                                                      string
	Source                                                                                                     string `json:"-"`
	Replicas                                                                                                   int
	Duration                                                                                                   time.Duration
	RollbackAvailable                                                                                          bool
	Key                                                                                                        string            `json:"-"`
	Labels                                                                                                     map[string]string `json:"-"`
	Container, Image, OldID, NewID, OldVersion, NewVersion, OldRevision, NewRevision, Service, WorkDir, Status string
}

func id(s string) string { return strings.TrimPrefix(s, "sha256:") }
func (e Event) Env() []string {
	return []string{
		"HOIST_CONTAINER=" + e.Container, "HOIST_IMAGE=" + e.Image,
		"HOIST_OLD_IMAGE_ID=" + id(e.OldID), "HOIST_NEW_IMAGE_ID=" + id(e.NewID),
		"HOIST_OLD_VERSION=" + e.OldVersion, "HOIST_NEW_VERSION=" + e.NewVersion,
		"HOIST_OLD_REVISION=" + e.OldRevision, "HOIST_NEW_REVISION=" + e.NewRevision,
		"HOIST_COMPOSE_SERVICE=" + e.Service, "HOIST_COMPOSE_WORKDIR=" + e.WorkDir,
	}
}

type destination struct {
	Channel, Endpoint, Token, Room string
	Rollup                         bool
}

func destinations(cfg, labels map[string]string) []destination {
	var out []destination
	for ch, suffix := range map[string]string{"discord": "webhook", "generic": "webhook", "slack": "webhook", "telegram": "bot_token", "ntfy": "url", "matrix": "homeserver", "teams": "webhook", "gotify": "url", "script": "notify"} {
		lookup := func(key string) string { return cfg["GLOBAL_"+strings.ToUpper(ch+"_"+key)] }
		get := func(global bool) destination {
			val := func(key string) string {
				if !global && labels[ch+"."+key] != "" {
					return labels[ch+"."+key]
				}
				if ch == "script" {
					return ""
				}
				return lookup(key)
			}
			d := destination{Channel: ch, Endpoint: val(suffix)}
			switch ch {
			case "telegram":
				d.Room = val("chat_id")
				if d.Room == "" {
					d.Endpoint = ""
				}
			case "ntfy", "matrix":
				// A label-supplied endpoint must never receive a global bearer token.
				if !global && labels[ch+"."+suffix] != "" {
					d.Token = labels[ch+".token"]
				} else {
					d.Token = val("token")
				}
				if ch == "matrix" {
					d.Room = val("room_id")
					if d.Room == "" || d.Token == "" {
						d.Endpoint = ""
					}
				}
			}
			return d
		}
		d := get(false)
		if cfg["WEBHOOK_ROLLUP"] == "true" && slices.Contains(strings.Split(cfg["WEBHOOK_ROLLUP_CHANNELS"], ","), ch) {
			if g := get(true); g.Endpoint != "" {
				d = g
				d.Rollup = true
			}
		}
		if d.Endpoint != "" {
			out = append(out, d)
		}
	}
	return out
}

type pending struct {
	queued                             bool
	Event                              Event
	Destination, Key, Service, Channel string
}
type journal struct {
	Last, Digest map[string]string
	Pending      []pending
	Failed       map[string]bool
	Sent         map[string]time.Time
}

func hash(v any) string { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }
func (j *journal) save(path string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".delivery-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(j)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Deliver runs under the application lock. Empty status resolves pending routes only.
func Deliver(ctx context.Context, cfg map[string]string, events []Event) error {
	_, err := DeliverCount(ctx, cfg, events)
	return err
}

func Cached(cfg map[string]string, e Event) string {
	digests, _ := Digests(cfg["CACHE_LOCATION"])
	return DigestFor(digests, e.Key)
}

func DeliverCount(ctx context.Context, cfg map[string]string, events []Event) (int, error) {
	r, err := DeliverReport(ctx, cfg, events)
	return r.Notified, err
}

// Delivered and Pending count individual channel events. Notified counts
// services whose last outstanding event was acknowledged during this run.
type Report struct {
	Delivered   int      `json:"delivered"`
	Pending     int      `json:"pending"`
	Failed      int      `json:"failed"`
	Notified    int      `json:"notified"`
	RateLimited []string `json:"rate_limited"`
}

// RC3 included rollup in its fingerprint. Accept either presentation only
// for the same service, recipient and credentials.
func routeKeys(key string, d destination) (string, string) {
	current := hash([]string{key, hash(d)})
	d.Rollup = !d.Rollup
	return current, hash([]string{key, hash(d)})
}

func DeliverReport(ctx context.Context, cfg map[string]string, events []Event) (Report, error) {
	report := Report{RateLimited: []string{}}
	path := filepath.Join(cfg["CACHE_LOCATION"], "delivery-v2.json")
	j, err := readJournal(cfg["CACHE_LOCATION"])
	if err != nil {
		return report, err
	}
	report.Pending = len(j.Pending)
	for i := range j.Pending {
		j.Pending[i].queued = true
	}
	if j.Last == nil {
		j.Last = map[string]string{}
	}
	if j.Digest == nil {
		j.Digest = map[string]string{}
	}
	if j.Failed == nil {
		j.Failed = map[string]bool{}
	}
	if j.Sent == nil {
		j.Sent = map[string]time.Time{}
	}
	policy, err := parsePolicy(cfg)
	if err != nil {
		return report, err
	}
	routes := map[string]destination{}
	changed := false
	for _, e := range events {
		e.ReleaseURL = releaseLink(e)
		for _, d := range destinations(cfg, e.Labels) {
			k, other := routeKeys(e.Key, d)
			routes[k], routes[other] = d, d
			if j.Last[k] == "" && !j.Failed[k] && (j.Last[other] != "" || j.Failed[other]) {
				k = other
			}
			if j.enqueue(policy, d, k, e) {
				changed = true
			}
		}
	}
	if changed {
		if err := j.save(path); err != nil {
			return report, err
		}
	}
	report.Pending = len(j.Pending)
	groups := map[string][]pending{}
	var order []string
	latest := map[string]string{}
	var errs []error
	for _, p := range j.Pending {
		latest[p.Service] = p.Event.NewID
		d, ok := routes[p.Destination]
		if !ok {
			report.Failed++
			errs = append(errs, fmt.Errorf("%s: notification destination unavailable", p.Event.Container))
			continue
		}
		if !policy.allows(d.Channel, p.Event.Status) {
			continue
		}
		group := p.Key
		if d.Rollup {
			group = hash(d)
		}
		if len(groups[group]) == 0 {
			order = append(order, group)
		}
		groups[group] = append(groups[group], p)
	}
	completed := map[string]string{}
	blocked := map[string]bool{}
	var discord discordLimits
	throttled := map[string]bool{}
	for _, key := range order {
		batch := groups[key]
		if blocked[batch[0].Destination] {
			continue
		}
		d := routes[batch[0].Destination]
		if d.Channel == "discord" && throttled[d.Endpoint] {
			continue
		}
		pages := [][]pending{batch}
		if d.Channel == "discord" && d.Rollup {
			pages = discordPages(batch)
		}
		for _, batch := range pages {
			err := send(ctx, cfg, d, batch, &discord)
			if discord.limited && len(report.RateLimited) == 0 {
				report.RateLimited = append(report.RateLimited, "discord")
			}
			if err != nil {
				report.Failed += len(batch)
				if errors.Is(err, errLimited) {
					throttled[d.Endpoint] = true
					if len(throttled) > 1 {
						break
					}
				}
				for _, p := range batch {
					blocked[p.Destination] = true
				}
				errs = append(errs, fmt.Errorf("%s: %w", d.Channel, err))
				break
			}
			sent := map[string]bool{}
			for _, p := range batch {
				sent[p.Key] = true
				j.Sent[p.Destination+p.Event.Status] = time.Now().UTC()
				completed[p.Service] = latest[p.Service]
			}
			j.Pending = slices.DeleteFunc(j.Pending, func(p pending) bool { return sent[p.Key] })
			if err := j.save(path); err != nil {
				return report, err
			}
			report.Delivered += len(batch)
			report.Pending = len(j.Pending)
		}
	}
	for _, p := range j.Pending {
		delete(completed, p.Service)
	}
	if len(completed) > 0 {
		for k, v := range completed {
			j.Digest[k] = v
		}
		if err := j.save(path); err != nil {
			return report, err
		}
	}
	report.Notified = len(completed)
	return report, errors.Join(errs...)
}

func request(ctx context.Context, seconds int, method, endpoint string, body []byte, headers http.Header, limits *discordLimits) error {
	client := http.Client{Timeout: time.Duration(seconds) * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := limits.do(ctx, endpoint, func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
		if err != nil || req.URL.Host == "" || (req.URL.Scheme != "https" && req.URL.Scheme != "http") {
			return nil, errors.New("invalid HTTP endpoint")
		}
		if headers != nil {
			req.Header = headers
		}
		req.Header.Set("User-Agent", "Hoist")
		resp, err := client.Do(req)
		if err != nil {
			return nil, errors.New("request failed")
		}
		return resp, nil
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
func Ping(ctx context.Context, cfg map[string]string, suffix string) error {
	endpoint := cfg["HEALTHCHECKS_PING_URL"]
	if endpoint == "" {
		return nil
	}
	if suffix != "" {
		endpoint = strings.TrimRight(endpoint, "/") + "/" + suffix
	}
	return request(ctx, 10, "GET", endpoint, nil, nil, nil)
}
func clip(s string, limit int) string {
	for i, r := range s {
		limit -= utf16.RuneLen(r)
		if limit < 0 {
			return s[:i]
		}
	}
	return s
}
func summary(batch []pending) string {
	msg := "Hoist run summary"
	for i, p := range batch {
		e := p.Event
		line := fmt.Sprintf("\n• [%s] %s (%s) %.11s → %.11s", e.Status, e.Container, e.Image, id(e.OldID), id(e.NewID))
		if e.Failure != "" {
			line = fmt.Sprintf("\n• [%s] %s (%s) — %s", e.Status, e.Container, e.Image, e.Failure)
		}
		if clip(msg+line, 4064) != msg+line {
			return fmt.Sprintf("%s\n+%d more", msg, len(batch)-i)
		}
		msg += line
	}
	return msg
}
func hook(ctx context.Context, command string, e Event) error {
	args := strings.Fields(command)
	if len(args) == 0 || !filepath.IsAbs(args[0]) {
		return errors.New("notify hook requires absolute path")
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = append(os.Environ(), e.Env()...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if cmd.Run() != nil {
		return errors.New("notify hook failed")
	}
	return nil
}
func send(ctx context.Context, cfg map[string]string, d destination, batch []pending, limits *discordLimits) error {
	e := batch[0].Event
	timeout, _ := strconv.Atoi(cfg["CURL_TIMEOUT"])
	if timeout <= 0 {
		timeout = 30
	}
	if d.Channel == "script" {
		ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		defer cancel()
		return hook(ctx, d.Endpoint, e)
	}
	title := "Hoist " + strings.ReplaceAll(e.Status, "_", " ")
	host := cfg["HOIST_HOSTNAME"]
	if host == "" {
		host, _ = os.Hostname()
	}
	msg := fmt.Sprintf("[%s] %s: %s", e.Container, title, e.Image)
	if host != "" {
		msg += "\nHost: " + host
	}
	if e.Failure != "" {
		msg += "\n" + e.Failure
	}
	if details := e.details(); details != "" {
		msg += "\n" + details
	}
	if d.Rollup && d.Channel != "discord" {
		title = "Hoist run summary"
		msg = summary(batch)
	}
	if e.Status == "self_update_available" {
		title = "Hoist update available: v" + e.NewVersion
		msg = title + " (current: v" + e.OldVersion + "). Run hoist --update. " + e.Image
	}
	method := "POST"
	headers := http.Header{"Content-Type": {"application/json"}}
	ts := time.Now().UTC().Format(time.RFC3339)
	type obj = map[string]any
	var payload obj
	switch d.Channel {
	case "generic":
		payload = obj{"type": e.Status, "timestamp": ts, "container": e.Container, "image": e.Image, "old_image_id": id(e.OldID), "new_image_id": id(e.NewID), "old_version": e.OldVersion, "new_version": e.NewVersion, "old_revision": e.OldRevision, "new_revision": e.NewRevision}
		payload["host"] = host
		for k, v := range map[string]string{"project": e.Project, "service": e.Service, "health": e.Health, "recovery": e.Recovery, "release_url": e.ReleaseURL, "failure": e.Failure} {
			if v != "" {
				payload[k] = v
			}
		}
		if e.Replicas > 0 {
			payload["replicas"] = e.Replicas
		}
		if e.Duration > 0 {
			payload["duration_ms"] = e.Duration.Milliseconds()
		}
		if e.RollbackAvailable {
			payload["rollback_available"] = true
		}
		if d.Rollup {
			payload = obj{"type": "rollup", "timestamp": ts, "message": msg}
		}
		if e.Status == "self_update_available" {
			payload = obj{"type": e.Status, "timestamp": ts, "current_version": e.OldVersion, "new_version": e.NewVersion, "release_url": e.Image}
		}
	case "discord":
		if !d.Rollup && e.Status != "self_update_available" {
			title = discordStatus(e.Status)
		}

		color := 3447003
		if e.Status == "update_failure" {
			color = 15158332
		} else if e.Status == "update_success" || e.Status == "update_recovered" {
			color = 3066993
		}
		if d.Rollup {
			title = "Hoist run summary"
			msg, color = discordSummary(batch)
		}
		if batch[0].queued {
			title = "Queued · " + title
		}
		embed := obj{"title": title, "timestamp": ts, "color": color, "footer": obj{"text": discordFooter(host, cfg["DISCORD_ACCOUNT"])}}
		if d.Rollup || e.Status == "self_update_available" || e.Status == "notification_test" {
			embed["description"] = msg
		} else {
			fields := []obj{{"name": "Container", "value": discordValue(e.Container)}, {"name": "Image", "value": discordValue(e.Image)}}
			if change := discordChange(e); change != "" {
				fields = append(fields, obj{"name": "Images", "value": change})
			}
			if e.Failure != "" {
				fields = append(fields, obj{"name": "Reason", "value": discordValue(e.Failure)})
			}
			e.OldVersion, e.NewVersion = "", "" // Already shown in the image transition above.
			if details := e.details(); details != "" {
				fields = append(fields, obj{"name": "Details", "value": clip(details, 1024)})
			}
			if e.OldRevision != "" && e.NewRevision != "" {
				fields = append(fields, obj{"name": "Revision", "value": fmt.Sprintf("%.6s → %.6s", e.OldRevision, e.NewRevision)})
			}
			embed["fields"] = fields
		}
		payload = obj{"username": "Hoist", "embeds": []obj{embed}, "allowed_mentions": obj{"parse": []string{}}}
	case "slack":
		payload = obj{"text": msg, "mrkdwn": false, "unfurl_links": false}
	case "telegram":
		d.Endpoint = "https://api.telegram.org/bot" + url.PathEscape(d.Endpoint) + "/sendMessage"
		payload = obj{"chat_id": d.Room, "text": clip(msg, 4096), "disable_web_page_preview": true}
	case "gotify":
		payload = obj{"title": title, "message": msg, "priority": 5}
	case "teams":
		payload = obj{"@type": "MessageCard", "@context": "https://schema.org/extensions", "summary": title, "title": title, "text": msg, "themeColor": "0076D7"}
	case "ntfy":
		headers.Set("Title", title)
		headers.Set("Priority", "default")
		headers.Set("Content-Type", "text/plain")
	case "matrix":
		method = "PUT"
		d.Endpoint = strings.TrimRight(d.Endpoint, "/") + "/_matrix/client/v3/rooms/" + url.PathEscape(d.Room) + "/send/m.room.message/" + hash(batch)
		payload = obj{"msgtype": "m.text", "body": msg}
	}
	if d.Token != "" {
		headers.Set("Authorization", "Bearer "+d.Token)
	}
	body := []byte(msg)
	if payload != nil {
		body, _ = json.Marshal(payload)
	}
	if d.Channel != "discord" {
		limits = nil
	}
	return request(ctx, timeout, method, d.Endpoint, body, headers, limits)
}

// Release uses the three global channels supported by v1 update checks.
func Release(ctx context.Context, cfg map[string]string, current, version, link string, delivered map[string]string) error {
	e := Event{Status: "self_update_available", OldVersion: current, NewVersion: version, Image: link}
	var errs []error
	policy, err := parsePolicy(cfg)
	if err != nil {
		return err
	}
	for _, ch := range []string{"discord", "slack", "generic"} {
		if !policy.allows(ch, e.Status) {
			continue
		}
		if endpoint := cfg["GLOBAL_"+strings.ToUpper(ch)+"_WEBHOOK"]; endpoint != "" {
			key := hash([]string{version, endpoint})
			if delivered[ch] == key {
				continue
			}
			if err := send(ctx, cfg, destination{Channel: ch, Endpoint: endpoint}, []pending{{Event: e}}, &discordLimits{}); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", ch, err))
			} else {
				delivered[ch] = key
			}
		}
	}
	return errors.Join(errs...)
}

// Channels describes configured routes without exposing addresses or credentials.
func Channels(cfg, labels map[string]string) []string {
	p, err := parsePolicy(cfg)
	if err != nil {
		return nil
	}
	var channels []string
	for _, d := range destinations(cfg, labels) {
		if p.channel[d.Channel] == "off" {
			continue
		}
		name := d.Channel
		if d.Rollup {
			name += " (rollup)"
		}
		if !p.allows(d.Channel, "update_success") {
			name += " (failures)"
		}
		channels = append(channels, name)
	}
	slices.Sort(channels)
	return channels
}
