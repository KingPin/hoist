package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Runtime holds validated settings used by the engine and renderer. Options
// preserves the text representation for config display and legacy adapters.
type Runtime struct {
	Mode, Target, Cache, MetricsFile, LogFile, LogFormat, LogLevel string
	MinFreeSpaceMB, MaxUpdates, MaxFailures                        int
	Parallel, PullParallel, DeployParallel, Keep, RetentionDays    int
	Quiet, JSON, Verbose, NoColor, Prune, BlockUnhealthy, Force    bool
	MinAge, Cooldown, Stabilize, Timeout, HealthTimeout, Interval  time.Duration
}

// ChecksReleases reports whether live runs under this effective UID check Hoist itself.
func (o Options) ChecksReleases(uid int) bool {
	owner := o["UPDATE_CHECK_UID"]
	return o["UPDATE_CHECK"] != "off" && (owner == "" || owner == strconv.Itoa(uid))
}

func (o Options) Runtime() Runtime {
	n := func(k string) int { v, _ := strconv.Atoi(o[k]); return v }
	d := func(k string) time.Duration { v, _ := time.ParseDuration(o[k]); return v }
	limit := max(1, n("PARALLEL"))
	capFor := func(key string) int {
		if v := n(key); v > 0 {
			return min(v, limit)
		}
		return limit
	}
	r := Runtime{Mode: "live", Cache: o["CACHE_LOCATION"], MetricsFile: o["METRICS_FILE"], LogFile: o["LOG_FILE"], LogFormat: o["LOG_FORMAT"], LogLevel: o["LOG_LEVEL"],
		MinFreeSpaceMB: n("MIN_FREE_SPACE_MB"), Parallel: limit, PullParallel: capFor("PULL_PARALLEL"), DeployParallel: capFor("DEPLOY_PARALLEL"), Keep: n("KEEP_PREVIOUS_IMAGES"), RetentionDays: n("IMAGE_RETENTION_DAYS"),
		Quiet: True(o["QUIET"]), JSON: True(o["JSON"]), Verbose: True(o["VERBOSE"]), NoColor: True(o["NO_COLOR"]), Prune: True(o["PRUNE_IMAGES"]), BlockUnhealthy: True(o["BLOCK_UNHEALTHY"]), Force: True(o["FORCE"]),
		MinAge: d("MIN_AGE"), Cooldown: d("COOLDOWN"), Stabilize: d("HEALTHCHECK_STABILIZE"), Timeout: o.Seconds("OPERATION_TIMEOUT"), HealthTimeout: o.Seconds("HEALTHCHECK_TIMEOUT"), Interval: o.Seconds("HEALTHCHECK_INTERVAL")}
	for _, k := range modes {
		if v, ok := o[k]; ok {
			r.Mode = strings.ReplaceAll(strings.ToLower(k), "_", "-")
			r.Target = v
			break
		}
	}
	if r.Mode == "live" && True(o["DRY_RUN"]) {
		r.Mode = "dry-run"
	}
	if r.Mode == "live" {
		r.MaxUpdates = n("MAX_UPDATES_PER_RUN")
		r.MaxFailures = n("MAX_CONSECUTIVE_FAILURES")
		// Observe each outcome before starting the next deployment.
		if r.MaxFailures > 0 {
			r.DeployParallel = 1
		}
	}
	return r
}

var modes = strings.Fields("CRON LIST UPDATE CHECK_CONFIG DOCTOR EXPLAIN SHOW_CONFIG HISTORY CHECK HOLD UNHOLD ROLLBACK RETRY TEST_NOTIFY PENDING RETRY_NOTIFY")
var target = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*/[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func validateModes(f Options) error {
	count := 0
	for _, k := range modes {
		if _, ok := f[k]; ok {
			count++
		}
	}
	if count > 1 {
		return errors.New("conflicting modes")
	}
	r := f.Runtime()
	if r.Quiet && (r.Verbose || r.JSON) {
		return errors.New("--quiet conflicts with --verbose and --json")
	}
	if r.Mode == "hold" {
		d, err := time.ParseDuration(f["FOR"])
		if err != nil || d <= 0 || d > 365*24*time.Hour {
			return errors.New("--hold requires --for with a positive duration up to 8760h")
		}
	} else if f["FOR"] != "" {
		return errors.New("--for requires --hold")
	}
	if r.Mode == "hold" || r.Mode == "unhold" {
		if f["DRY_RUN"] != "" || f["ONLY"] != "" || f["EXCLUDE"] != "" || !(target.MatchString(r.Target) || target.MatchString("project/"+r.Target)) {
			return errors.New("specify one service or project/service without filters or --dry-run")
		}
	}
	if r.Mode == "retry" || r.Mode == "rollback" {
		if !target.MatchString(r.Target) || f["ONLY"] != "" || f["EXCLUDE"] != "" {
			return errors.New("specify exactly one project/service without filters")
		}
	}
	if f["DRY_RUN"] != "" && (r.Mode == "retry" || r.Mode == "rollback" || r.Mode == "test-notify" || r.Mode == "retry-notify") {
		return errors.New("cannot combine a manual operation with --dry-run")
	}
	if (r.JSON || r.Quiet) && (r.Mode == "cron" || r.Mode == "update") {
		return errors.New("unsupported output mode for scheduling or self-update")
	}
	return nil
}
func (o Options) Redacted() map[string]string {
	out := map[string]string{}
	for k, v := range o {
		if v != "" && (strings.HasPrefix(k, "GLOBAL_") || k == "HEALTHCHECKS_PING_URL" || k == "DOCKER_HOST") {
			v = "[redacted]"
		}
		out[k] = v
	}
	return out
}
func (o Options) validateSettings() error {
	for _, k := range strings.Fields("MIN_AGE COOLDOWN HEALTHCHECK_STABILIZE NOTIFY_COOLDOWN") {
		if d, err := time.ParseDuration(o[k]); err != nil || d < 0 || d > 365*24*time.Hour {
			return fmt.Errorf("invalid %s duration", k)
		}
	}
	for _, k := range []string{"KEEP_PREVIOUS_IMAGES", "IMAGE_RETENTION_DAYS"} {
		if n, err := strconv.ParseUint(o[k], 10, 16); err != nil || n > 3650 {
			return fmt.Errorf("invalid %s", k)
		}
	}
	if s := o["LOG_FORMAT"]; s != "json" && s != "text" {
		return errors.New("invalid LOG_FORMAT")
	}
	switch o["LOG_LEVEL"] {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("invalid LOG_LEVEL")
	}
	paths := map[string]bool{o["CONFIG"]: true}
	for _, key := range []string{"LOG_FILE", "METRICS_FILE"} {
		if o[key] == "" {
			continue
		}
		path, err := filepath.Abs(o[key])
		if err != nil {
			return err
		}
		base := filepath.Base(path)
		reserved := base == ".migrated-v2" || base == "hoist.lock" || base == "delivery-v2.json" || base == "release-v2.json" || strings.HasPrefix(base, "history-") || strings.HasPrefix(base, "service-")
		if paths[path] || reserved && (filepath.Dir(path) == filepath.Clean(o["CACHE_LOCATION"]) || filepath.Dir(path) == o["MIGRATE_TO"]) {
			return fmt.Errorf("%s conflicts with a Hoist file", key)
		}
		paths[path] = true
	}
	return ValidatePolicies(o["NOTIFY_POLICIES"])
}
