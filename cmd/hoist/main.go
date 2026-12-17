package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/engine"
	"github.com/KingPin/hoist/v2/internal/notify"
	"github.com/KingPin/hoist/v2/internal/scheduler"
	"github.com/KingPin/hoist/v2/internal/selfupdate"
)

var version = "2.2.1"

// Distribution builds set this with -X. Versioned go install builds carry module metadata.
var upgrade string

func init() {
	if info, ok := debug.ReadBuildInfo(); ok && upgrade == "" && info.Main.Path == "github.com/KingPin/hoist/v2" && info.Main.Version != "" && info.Main.Version != "(devel)" {
		upgrade = "go install github.com/KingPin/hoist/v2/cmd/hoist@latest"
	}
}

const usage = `hoist — update or notify about Compose services selected by labels

  --config PATH         Override HOIST_CONFIG, executable directory, /etc/hoist
  --check-config        Validate configuration and exit
  --show-config         Show effective settings with credentials redacted
  --doctor              Diagnose the installation without making changes
  --explain             Explain service selection and policy gates
  --check               Compare registry metadata without pulling layers
  --history             List recent attempts (--only project/service)
  --hold SERVICE --for 24h    Pause updates for a service or project/service
  --unhold SERVICE            Remove a temporary hold
  --rollback PROJECT/SERVICE   Restore previous local image after confirmation
  --retry PROJECT/SERVICE      Retry a suppressed image after confirmation
  --force               Skip confirmation for a targeted action or self-update
  --pending             Inspect undelivered notifications
  --retry-notify        Retry saved deliveries via current routes
  --test-notify [CHANNEL]      Probe configured global webhooks
  --quiet               Only show changes and warnings
  --json                Write machine-readable results
  --no-color            Disable terminal colors (also NO_COLOR)
  --list, --status      Show running containers and policy
  --dry-run             Report eligibility without pulling or changing state
  --tag TAG             Select a label namespace
  --only A,B            Include named containers
  --exclude A,B         Exclude named containers (wins over --only)
  --parallel N          Limit concurrent workers (0 or 1 runs serially)
  --verbose             Show timings, lookup methods and slow operations
  --update [--force]    Show release notes and install a verified Hoist release
  --force-update-check  Ignore the release cache this run
  --cron [install|remove|print|status]
    --scope user|system --backend cron|systemd --schedule EXPR
    --user USER --docker-host URI
  --version             Print the version
  --help, -h, -?        Show help`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:])
	cancel()
	os.Exit(code)
}

func run(ctx context.Context, args []string) int {
	log.SetFlags(0)
	log.SetOutput(os.Stderr)
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	opts, err := config.Parse(args, executable)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	switch {
	case opts["VERSION"] != "":
		fmt.Println("hoist v" + version)
	case opts["HELP"] != "":
		fmt.Println(usage)
	case opts["CHECK_CONFIG"] != "":
		fmt.Println("Configuration valid")
	default:
		client := docker.Client{Binary: opts["DOCKER_BINARY"], Timeout: opts.Seconds("OPERATION_TIMEOUT")}
		if err = execute(ctx, client, opts); err != nil {
			cfg := opts.Runtime()
			printFailure(err, !cfg.JSON && cfg.Mode != "list")
			return 1
		}
	}
	return 0
}

// Keep run-level errors even when individual service failures were printed.
func printFailure(err error, rendered bool) {
	if rendered {
		switch e := err.(type) {
		case engine.ServiceError:
			return
		case interface{ Unwrap() []error }:
			for _, cause := range e.Unwrap() {
				printFailure(cause, true)
			}
			return
		}
	}
	fmt.Fprintln(os.Stderr, err)
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func execute(ctx context.Context, client docker.Client, opts config.Options) error {
	cfg := opts.Runtime()
	client.MinFreeSpaceMB = cfg.MinFreeSpaceMB
	_, disabled := os.LookupEnv("NO_COLOR")
	color := !cfg.NoColor && !disabled && os.Getenv("TERM") != "dumb"
	u := &output{cfg: cfg, start: time.Now(), color: color && isTerminal(os.Stdout), errorColor: color && isTerminal(os.Stderr)}
	if u.color {
		u.terminal = os.Stdout
	}
	log.SetOutput(u)
	defer log.SetOutput(os.Stderr)
	switch cfg.Mode {
	case "cron":
		return scheduler.Run(ctx, opts)
	case "show-config", "history", "pending", "list", "doctor", "check", "dry-run", "explain":
		return u.inspect(ctx, client, opts)
	case "test-notify":
		n, err := notify.Test(ctx, opts, cfg.Target)
		return u.delivery(n, err)
	case "rollback", "retry":
		if !cfg.Force {
			if cfg.JSON || cfg.Quiet {
				return errors.New("manual operation requires confirmation or --force")
			}
			fmt.Fprintf(os.Stderr, "%s %s? This changes running containers. Type yes to continue: ", cfg.Mode, cfg.Target)
			var response string
			if _, err := fmt.Scanln(&response); err != nil || response != "yes" {
				return errors.New("cancelled")
			}
		}
	case "update":
		if upgrade != "" {
			return fmt.Errorf("package-managed installation, upgrade with %s", upgrade)
		}
		if opts["DRY_RUN"] != "" {
			fmt.Println("[dry-run] would check for a verified release and replace the executable")
			return nil
		}
	case "live", "retry-notify", "hold", "unhold":
	default:
		return errors.New("unsupported operation")
	}
	release, held, err := opts.AcquireState()
	if err != nil {
		return err
	}
	if held {
		if cfg.Mode != "live" {
			return errors.New("another Hoist run holds the lock")
		}
		if cfg.JSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"status": "locked"})
		}
		u.log(slog.LevelInfo, "Another Hoist run holds the lock, exiting.")
		return nil
	}
	defer release()
	cfg.Cache = opts["CACHE_LOCATION"]
	if cfg.Mode == "hold" || cfg.Mode == "unhold" {
		services, err := client.Discover(ctx)
		if err != nil {
			return err
		}
		result, err := engine.SetHold(services, opts, time.Now())
		if err != nil {
			return err
		}
		if cfg.JSON {
			return json.NewEncoder(os.Stdout).Encode(result)
		}
		if !cfg.Quiet {
			if result.Until == nil {
				fmt.Println(result.Target, "temporary hold cleared")
			} else {
				fmt.Println(result.Target, "held until", result.Until.Format(time.RFC3339))
			}
		}
		return nil
	}
	if cfg.LogFile != "" {
		f, err := os.OpenFile(cfg.LogFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
		u.file = logger(f, cfg)
	}
	if cfg.Mode == "retry-notify" {
		events, err := notificationRoutes(ctx, client, opts)
		if err != nil {
			return err
		}
		r, err := notify.RetryReport(ctx, opts, events)
		if cfg.JSON {
			return errors.Join(err, json.NewEncoder(os.Stdout).Encode(struct {
				notify.Report
				Success bool `json:"success"`
			}{r, err == nil}))
		}
		fmt.Println(deliverySummary(r))
		return err
	}
	live := cfg.Mode == "live"
	if live || cfg.Mode == "update" {
		if upgrade == "" {
			err = selfupdate.Check(ctx, opts, version, !live, cfg.Force, opts["FORCE_UPDATE_CHECK"] != "")
		}
		if !live {
			return err
		}
		if err != nil {
			u.log(slog.LevelWarn, "Hoist release check: "+err.Error())
		}
		if !engine.InWindow(opts["MAINTENANCE_WINDOW"], time.Now().Format("15:04")) {
			if cfg.JSON {
				if err := json.NewEncoder(os.Stdout).Encode(map[string]string{"status": "outside_window"}); err != nil {
					return err
				}
			} else {
				u.log(slog.LevelInfo, "Outside maintenance window, skipping.")
			}
			return notify.Ping(ctx, opts, "")
		}
		if err = notify.Ping(ctx, opts, "start"); err != nil {
			u.log(slog.LevelWarn, "Heartbeat: "+err.Error())
		}
	}
	stop := u.monitor()
	rows, runErr := engine.Run(ctx, client, opts, u.progress)
	var events []notify.Event
	views := make([]serviceView, 0, len(rows))
	for _, r := range rows {
		if r.Notify {
			events = append(events, r.Event())
		}
		views = append(views, describe(r, cfg.Verbose, opts))
	}
	u.activity(engine.Progress{Stage: "notify"})
	report, deliveryErr := notify.DeliverReport(ctx, opts, events)
	u.activity(engine.Progress{Stage: "notify", Elapsed: 1})
	stop()
	u.notifications = &report
	if deliveryErr != nil {
		u.log(slog.LevelWarn, "Notification failure: "+deliveryErr.Error())
	}
	if live {
		if runErr == nil && cfg.Prune {
			runErr = client.Prune(ctx)
		}
		if cfg.MetricsFile != "" {
			runErr = errors.Join(runErr, u.metrics(cfg.MetricsFile, views, runErr == nil, time.Since(u.start)))
		}
		suffix := ""
		if runErr != nil {
			suffix = "fail"
		}
		if err = notify.Ping(ctx, opts, suffix); err != nil {
			u.log(slog.LevelWarn, "Heartbeat: "+err.Error())
		}
	}
	return u.report(views, report.Notified, runErr)
}
func (u *output) delivery(n int, err error) error {
	if u.cfg.JSON {
		return errors.Join(err, json.NewEncoder(os.Stdout).Encode(map[string]any{"delivered": n, "success": err == nil}))
	}
	fmt.Printf("%d delivered\n", n)
	return err
}

func notificationRoutes(ctx context.Context, client docker.Client, opts config.Options) ([]notify.Event, error) {
	services, err := client.Discover(ctx)
	if err != nil {
		return nil, err
	}
	var events []notify.Event
	for _, p := range engine.Plan(services, opts, time.Now()) {
		if p.Notify {
			events = append(events, notify.Event{Key: p.Key, Labels: p.Labels})
		}
	}
	return events, nil
}
