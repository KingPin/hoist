# Hoist

Hoist checks running Docker Compose services for newer images. Use labels to choose which services can update automatically and which should only send notifications. Hoist treats replicas as one service and checks the running configuration against Compose before deployment.

**[Go v2.2.1](https://github.com/KingPin/hoist/releases/tag/v2.2.1) is the stable release.** The installer selects Go by default. Bash v1 users must [migrate explicitly](docs/v2-operations.md#try-v2-alongside-v1). To keep using Bash, follow the [v1.9.2 guide](docs/v1-bash.md).

**New in v2.2.1** — Install with Go, Homebrew or a Linux package. Standalone installations keep the built-in updater.

## Install Hoist v2

Hoist requires Linux or macOS on amd64 or arm64, the Docker CLI, the Compose plugin and access to the intended daemon. Choose one installation method. When switching methods, check `type -a hoist` and existing schedules. An older `/usr/local/bin/hoist` can still take precedence over `/usr/bin/hoist`. Run `hoist --doctor` before resuming scheduled jobs.

### Package managers

| Method | Install |
| --- | --- |
| Go 1.23+ | `go install github.com/KingPin/hoist/v2/cmd/hoist@latest` |
| Homebrew | `brew install kingpin/tap/hoist` |
| Debian or Ubuntu | `sudo apt install ./hoist-2.2.1-amd64.deb` |
| Fedora or compatible | `sudo dnf install ./hoist-2.2.1-amd64.rpm` |

Download the appropriate [release file](https://github.com/KingPin/hoist/releases/tag/v2.2.1) first for APT or DNF. Substitute `arm64` on ARM. Follow [release verification](docs/verification.md) with the package filename. On Arch, download and review the release's `PKGBUILD`, then run `makepkg -si` in its directory as a regular user.

These installations leave your configuration and schedules alone. Linux packages include `/usr/share/doc/hoist/hoist.conf.example`. For a new setup, copy the [example](hoist.conf.example) to `/etc/hoist/hoist.conf` with mode 0600, owned by the account running Hoist. You can also use `--config PATH`.

Package builds skip built-in Hoist release checks and replacement, including `UPDATE_CHECK=update`. To upgrade, repeat the Go command, run `brew upgrade hoist`, or install the next package file. Local APT and DNF installs do not add a repository.

### Standalone installer

The installer needs Bash, curl and either sha256sum or shasum.

If you already run Hoist on a schedule, [rehearse the migration](docs/v2-operations.md) first. Replacing the executable also changes what the next scheduled job runs. The noninteractive option skips the scheduling prompt and leaves existing jobs in place.

Download and review the pinned installer.

```sh
curl -fsSLo install.sh https://raw.githubusercontent.com/KingPin/hoist/v2.2.1/install.sh
less install.sh
```

Install the pinned release without changing schedules.

```sh
HOIST_VERSION=v2.2.1 HOIST_NONINTERACTIVE=1 bash install.sh
hoist --version
```

The installer checks the download and binary version, saves an existing executable as `/usr/local/bin/hoist.previous` and installs `/usr/local/bin/hoist`. It preserves an existing `/etc/hoist/hoist.conf` or seeds one with mode 0600. See [release verification](docs/verification.md) for provenance checks.

## Usage

**Running `hoist` alone starts a live run.** Start with these read-only commands as the account that will run Hoist.

```sh
hoist --check-config
hoist --doctor
hoist --list --verbose
hoist --explain
hoist --dry-run
hoist --check --parallel 4 --verbose
hoist --pending --verbose
```

- `--doctor` checks the installation, schedules, health and Compose configuration.
- `--explain` describes selection and policy decisions. `--dry-run` gives a compact readiness report. Both use local data.
- `--check` contacts registries without pulling layers or deploying. Verbose output shows the lookup method, fallback reasons and timings. Supported Docker Hub and GHCR logins work directly over HTTPS. Hoist also verifies digest pins and supports anonymous checks for public Stirling PDF images. See the [lookup and fallback rules](docs/v2-operations.md#v2-command-guide).
- `--pending` inspects queued notifications. `--retry-notify` **sends** them.

Limit a preview by running container name with `hoist --dry-run --only demo-web-1`. A blocked preflight returns exit 1 in previews and checks. Review the original Compose files, profiles and environment before proceeding. Services built locally without an image reference are skipped.

## Choose what can update

For a notification-only service, add these labels to its Compose service definition and configure a destination in the [configuration file](hoist.conf.example).

```yaml
services:
  web:
    image: nginx:alpine
    labels:
      com.sumguy.hoist.update: "false"
      com.sumguy.hoist.notify: "true"
```

Set `com.sumguy.hoist.update` to `"true"` to allow updates. Hoist reads labels from running containers, so apply label changes through Compose before checking again. The `com.sumguy.hoist.*` prefix takes precedence over legacy `org.hotio.pullio.*` labels.

Use a health check to verify deployments. Review image pins and update groups before a live run. Automatic rollback is opt-in via `ROLLBACK_DEFAULT=true` or a service rollback label. It requires the previous image and cannot reverse database migrations. Keep `PRUNE_IMAGES=false` to avoid daemon-wide pruning, especially when migrating an existing configuration.

## Operations

- [Configuration, migration, update policies and exit behavior](docs/v2-operations.md)
- [Notifications, Discord summaries and retry queues](docs/notifications-v2.md)
- [Recovery and rollback](docs/recovery-v2.md)
- [Rolling updates](docs/rolling.md)
- [Scheduling](docs/scheduling.md)
- [Build and release verification](docs/verification.md)
