// Package config reads declarative hoist.conf assignments without invoking a shell.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Options map[string]string

func True(v string) bool {
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
func (o Options) Seconds(k string) time.Duration {
	n, _ := strconv.Atoi(o[k])
	return time.Duration(n) * time.Second
}

func defaults() Options {
	o := Options{
		"MIN_FREE_SPACE_MB": "0", "MAX_UPDATES_PER_RUN": "0", "MAX_CONSECUTIVE_FAILURES": "0", "UPDATE_CHECK_UID": "",
		"KEEP_PREVIOUS_IMAGES": "2", "IMAGE_RETENTION_DAYS": "7", "BLOCK_UNHEALTHY": "true", "HEALTHCHECK_STABILIZE": "0s", "MIN_AGE": "0s", "COOLDOWN": "0s",
		"NOTIFY_FAILURES_ONLY": "false", "NOTIFY_RECOVERY": "false", "NOTIFY_COOLDOWN": "0s", "NOTIFY_POLICIES": "", "METRICS_FILE": "", "LOG_FORMAT": "text", "LOG_LEVEL": "info",
		"PULL_PARALLEL": "0", "DEPLOY_PARALLEL": "0", "PARALLEL": "1", "DOCKER_BINARY": "docker", "PRUNE_IMAGES": "false", "SUMMARY_LIST_NAMES": "true", "CURL_TIMEOUT": "30", "WEBHOOK_ROLLUP_CHANNELS": "discord,slack,generic", "HEALTHCHECK_TIMEOUT": "120", "HEALTHCHECK_INTERVAL": "2", "UPDATE_CHECK": "notify", "UPDATE_CHECK_CACHE_TTL": "21600", "OPERATION_TIMEOUT": "600"}
	for _, k := range strings.Fields("LOG_FILE TAG VERBOSE MAINTENANCE_WINDOW HOIST_HOSTNAME DISCORD_ACCOUNT HEALTHCHECKS_PING_URL WEBHOOK_ROLLUP ROLLBACK_DEFAULT") {
		o[k] = ""
	}
	for _, k := range strings.Fields("DISCORD_WEBHOOK SLACK_WEBHOOK GENERIC_WEBHOOK TELEGRAM_BOT_TOKEN TELEGRAM_CHAT_ID GOTIFY_URL NTFY_URL NTFY_TOKEN TEAMS_WEBHOOK MATRIX_HOMESERVER MATRIX_ROOM_ID MATRIX_TOKEN") {
		o["GLOBAL_"+k] = ""
	}
	for _, k := range strings.Fields("DOCKER_BINARY CURL_TIMEOUT UPDATE_CHECK UPDATE_CHECK_CACHE_TTL") {
		if v := os.Getenv(k); v != "" {
			o[k] = v
		}
	}
	return o
}

func Parse(args []string, executable string) (Options, error) {
	flags := Options{}
	for i := 0; i < len(args); i++ {
		arg, v, eq := strings.Cut(args[i], "=")
		switch arg {
		case "--status":
			arg = "--list"
		case "-?", "-h":
			arg = "--help"
		}
		switch arg {
		case "--quiet", "--json", "--no-color", "--check", "--doctor", "--explain", "--show-config", "--history", "--pending", "--retry-notify", "--help", "--version", "--verbose", "--dry-run", "--list", "--force", "--update", "--force-update-check", "--check-config":
			if eq {
				return nil, fmt.Errorf("%s takes no value", arg)
			}
			v = "true"
		case "--test-notify":
			if !eq {
				if i+1 == len(args) || strings.HasPrefix(args[i+1], "-") {
					break // Only an omitted channel selects every destination.
				}
				i++
				v = args[i]
			}
			if v == "" || strings.ContainsAny(v, "\r\n") {
				return nil, errors.New("invalid channel")
			}
		case "--cron":
			if eq {
				return nil, errors.New("use --cron <action>")
			}
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				v = args[i]
				if v == "" {
					return nil, errors.New("empty action")
				}
			}
		case "--hold", "--unhold", "--for", "--rollback", "--retry", "--config", "--parallel", "--tag", "--only", "--exclude", "--schedule", "--user", "--scope", "--backend", "--docker-host":
			if !eq && i+1 < len(args) {
				i++
				v = args[i]
			}
			if v == "" || strings.HasPrefix(v, "--") || strings.ContainsAny(v, "\r\n") {
				return nil, fmt.Errorf("%s requires a value", arg)
			}
		default:
			return nil, errors.New("unexpected argument (see --help)")
		}
		flags[strings.ToUpper(strings.ReplaceAll(arg[2:], "-", "_"))] = v
	}
	if flags["HELP"] != "" || flags["VERSION"] != "" {
		return flags, nil
	}
	_, cron := flags["CRON"]
	if !cron {
		for _, k := range strings.Fields("DOCKER_HOST SCHEDULE SCOPE USER BACKEND") {
			if flags[k] != "" {
				return nil, errors.New("scheduler flags require --cron")
			}
		}
	}
	if err := validateModes(flags); err != nil {
		return nil, err
	}
	o := defaults()
	path := flags["CONFIG"]
	if path == "" {
		if explicit, ok := os.LookupEnv("HOIST_CONFIG"); ok {
			if explicit == "" {
				return nil, errors.New("empty HOIST_CONFIG")
			}
			path = explicit
		} else {
			for _, p := range []string{filepath.Join(filepath.Dir(executable), "hoist.conf"), "/etc/hoist/hoist.conf"} {
				if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
					path = p
					break
				}
			}
		}
	}
	if path != "" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if err = o.load(abs); err != nil {
			return nil, err
		}
		flags["CONFIG"] = abs
	}
	for k, v := range flags {
		o[k] = v
	}
	if !cron {
		if err := o.resolveCache(os.Geteuid()); err != nil {
			return nil, err
		}
	} else if _, set := o["CACHE_LOCATION"]; !set {
		o["CACHE_LOCATION"] = "/tmp"
	}
	o["WEBHOOK_ROLLUP_CHANNELS"] = strings.Join(strings.Fields(o["WEBHOOK_ROLLUP_CHANNELS"]), "")
	if err := o.validate(); err != nil {
		return nil, err
	}
	if cron {
		return flags, nil
	}
	return o, nil
}

var settingName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]{0,63}$`)

func (o Options) load(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for n := 1; scanner.Scan(); n++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, raw, eq := strings.Cut(line, "=")
		_, known := o[key]
		if eq && !known && key != "CACHE_LOCATION" && settingName.MatchString(key) {
			return fmt.Errorf("%s line %d: unknown setting %s (check spelling and Hoist version)", path, n, key)
		}
		v, ok := value(raw)
		if !eq || (!known && key != "CACHE_LOCATION") || !ok {
			return fmt.Errorf("%s line %d: unsupported assignment or shell expression", path, n)
		}
		o[key] = v
	}
	return scanner.Err()
}

var variable = regexp.MustCompile(`^\$(?:\{([a-zA-Z_][a-zA-Z_0-9]*)\}|([a-zA-Z_][a-zA-Z_0-9]*))`)

func value(s string) (string, bool) {
	if strings.IndexByte(s, 0) >= 0 {
		return "", false
	}
	var b strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == quote && quote != 0:
			quote = 0
		case quote == '\'':
			b.WriteByte(c)
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
		case quote == 0 && (c == ' ' || c == '\t'):
			rest := strings.TrimSpace(s[i:])
			return b.String(), rest == "" || strings.HasPrefix(rest, "#")
		case c == '\\':
			i++
			if i >= len(s) {
				return "", false
			}
			b.WriteByte(s[i])
		case c == '$':
			match := variable.FindStringSubmatch(s[i:])
			if match == nil {
				return "", false
			}
			v, ok := os.LookupEnv(match[1] + match[2])
			if !ok {
				return "", false
			}
			b.WriteString(v)
			i += len(match[0]) - 1
		case c == '`' || c == 0 || quote == 0 && strings.ContainsRune(";&|()<>", rune(c)):
			return "", false
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), quote == 0
}

func (o Options) validate() error {
	if uid := o["UPDATE_CHECK_UID"]; uid != "" {
		n, err := strconv.ParseUint(uid, 10, 32)
		if err != nil || n == 1<<32-1 {
			return errors.New("invalid UPDATE_CHECK_UID")
		}
		o["UPDATE_CHECK_UID"] = strconv.FormatUint(n, 10)
	}
	for _, k := range strings.Fields("MIN_FREE_SPACE_MB MAX_UPDATES_PER_RUN MAX_CONSECUTIVE_FAILURES PULL_PARALLEL DEPLOY_PARALLEL PARALLEL UPDATE_CHECK_CACHE_TTL") {
		if _, err := strconv.ParseUint(o[k], 10, 31); err != nil {
			return fmt.Errorf("invalid %s", k)
		}
	}
	for _, k := range strings.Fields("CURL_TIMEOUT HEALTHCHECK_TIMEOUT HEALTHCHECK_INTERVAL OPERATION_TIMEOUT") {
		n, err := strconv.ParseUint(o[k], 10, 31)
		if err != nil || n == 0 {
			return fmt.Errorf("invalid %s", k)
		}
	}
	for _, k := range strings.Fields("BLOCK_UNHEALTHY NOTIFY_FAILURES_ONLY NOTIFY_RECOVERY VERBOSE PRUNE_IMAGES SUMMARY_LIST_NAMES WEBHOOK_ROLLUP ROLLBACK_DEFAULT") {
		// Doctor distinguishes the implicit rollback policy from an explicit opt-out.
		if k == "ROLLBACK_DEFAULT" && o[k] == "" {
			continue
		}
		if !True(o[k]) && !slices.Contains([]string{"", "0", "no", "off", "false"}, strings.ToLower(o[k])) {
			return fmt.Errorf("invalid %s", k)
		}
		o[k] = strconv.FormatBool(True(o[k]))
	}
	for k, v := range o {
		if v != "" && (strings.HasSuffix(k, "_WEBHOOK") || strings.HasSuffix(k, "_URL") || k == "GLOBAL_MATRIX_HOMESERVER") {
			u, err := url.Parse(v)
			if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
				return fmt.Errorf("invalid %s URL", k)
			}
		}
	}
	if !slices.Contains([]string{"off", "notify", "update"}, o["UPDATE_CHECK"]) {
		return errors.New("invalid UPDATE_CHECK")
	}
	if w := o["MAINTENANCE_WINDOW"]; w != "" {
		if len(w) != 11 || w[5] != '-' {
			return errors.New("expected HH:MM-HH:MM")
		}
		for _, s := range []string{w[:5], w[6:]} {
			if _, err := time.Parse("15:04", s); err != nil {
				return errors.New("invalid maintenance window")
			}
		}
	}
	if !filepath.IsAbs(o["CACHE_LOCATION"]) || o["DOCKER_BINARY"] == "" {
		return errors.New("require absolute CACHE_LOCATION and nonempty DOCKER_BINARY")
	}
	return o.validateSettings()
}
