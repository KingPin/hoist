package main

import (
	"context"
	"fmt"
	"github.com/KingPin/hoist/internal/notify"
	"github.com/KingPin/hoist/internal/scheduler"
	"github.com/KingPin/hoist/internal/selfupdate"
	"github.com/KingPin/hoist/internal/state"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/KingPin/hoist/internal/config"
	"github.com/KingPin/hoist/internal/docker"
	"github.com/KingPin/hoist/internal/engine"
)

var version = "2.0.0-rc.1"

const usage = `hoist — update or notify about Compose services selected by labels

  --config PATH         Override HOIST_CONFIG, executable directory, /etc/hoist
  --check-config        Validate configuration and exit
  --list, --status      Show running containers and policy
  --dry-run             Report eligibility without pulling or changing state
  --tag TAG             Select a label namespace
  --only A,B            Include named containers
  --exclude A,B         Exclude named containers (wins over --only)
  --parallel N          Limit concurrent workers (0 or 1 runs serially)
  --verbose             Include skipped services
  --update [--force]    Install a verified Hoist release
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
	log.SetFlags(log.Ltime)
	log.SetOutput(os.Stdout)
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
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return 0
}

func execute(ctx context.Context, client docker.Client, opts config.Options) error {
	switch opts.Runtime().Mode {
	case "cron", "live", "list", "update", "dry-run":
	default:
		return fmt.Errorf("unsupported operation")
	}
	if _, cron := opts["CRON"]; cron {
		return scheduler.Run(ctx, opts)
	}
	explicit := opts["UPDATE"] != ""
	if opts["LIST"] != "" || opts["DRY_RUN"] != "" {
		if explicit {
			fmt.Println("[dry-run] would check for a verified release and replace the executable")
			return nil
		}
		services, err := client.Discover(ctx)
		if err != nil {
			return err
		}
		return engine.Preview(engine.Plan(services, opts, time.Now()), opts)
	}
	release, held, err := state.Acquire(opts["CACHE_LOCATION"])
	if err != nil {
		return err
	}
	if held {
		log.Print("Another hoist run holds the lock, exiting.")
		return nil
	}
	defer release()
	if path := opts["LOG_FILE"]; path != "" {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
		defer log.SetOutput(os.Stdout)
		log.SetOutput(io.MultiWriter(os.Stdout, f))
	}
	err = selfupdate.Check(ctx, opts, version, explicit, opts["FORCE"] != "", opts["FORCE_UPDATE_CHECK"] != "")
	if explicit {
		return err
	}
	if err != nil {
		log.Printf("Hoist release check: %v", err)
	}
	if !engine.InWindow(opts["MAINTENANCE_WINDOW"], time.Now().Format("15:04")) {
		log.Print("Outside maintenance window, skipping.")
		return notify.Ping(ctx, opts, "")
	}
	if err = notify.Ping(ctx, opts, "start"); err != nil {
		log.Printf("Heartbeat: %v", err)
	}
	rows, runErr := engine.Run(ctx, client, opts)
	var events []notify.Event
	for _, r := range rows {
		if r.Notify {
			events = append(events, r.Event())
		}
	}
	n, deliveryErr := notify.DeliverCount(ctx, opts, events)
	if deliveryErr != nil {
		log.Printf("notify_failed: %v", deliveryErr)
	}
	summary(rows, n, opts)
	if runErr == nil && config.True(opts["PRUNE_IMAGES"]) {
		runErr = client.Prune(ctx)
	}
	suffix := ""
	if runErr != nil {
		suffix = "fail"
		log.Printf("Run failed: %v", runErr)
	}
	if err = notify.Ping(ctx, opts, suffix); err != nil {
		log.Printf("Heartbeat: %v", err)
	}
	return runErr
}

func summary(rows []engine.Result, notified int, o config.Options) {
	counts := map[string]int{}
	var updated, failed []string
	for _, r := range rows {
		name := r.Selected[0]
		if r.Status != "skipped" || config.True(o["VERBOSE"]) {
			log.Printf("%s: %s", name, r.Status)
		}
		counts[r.Status]++
		counts[r.Recovery]++
		if r.Status == "updated" {
			updated = append(updated, name)
		}
		if r.Err != nil {
			failed = append(failed, name)
		}
	}
	text := fmt.Sprintf("%d updated", len(updated))
	names := config.True(o["SUMMARY_LIST_NAMES"])
	if names && len(updated) > 0 {
		text += " [" + strings.Join(updated, ", ") + "]"
	}
	if len(failed) > 0 {
		text += fmt.Sprintf(" (%d failed", len(failed))
		if names {
			text += ": " + strings.Join(failed, ", ")
		}
		text += ")"
	}
	text += fmt.Sprintf(", %d notified, %d no-change, %d skipped", notified, counts["no_change"], counts["skipped"])
	for _, key := range strings.Fields("unhealthy rolled_back rollback_failed paused known_bad constraint_blocked group_aborted not_compose_managed") {
		if n := counts[key]; n > 0 {
			text += fmt.Sprintf(", %d %s", n, strings.ReplaceAll(key, "_", "-"))
		}
	}
	log.Printf("Run complete: %s", text)
}
