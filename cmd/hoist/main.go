package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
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
	if _, cron := opts["CRON"]; cron || opts["UPDATE"] != "" || opts["LIST"] == "" && opts["DRY_RUN"] == "" {
		return fmt.Errorf("live operations disabled in preview")
	}
	services, err := client.Discover(ctx)
	if err != nil {
		return err
	}
	return engine.Preview(engine.Plan(services, opts, time.Now()), opts)
}
