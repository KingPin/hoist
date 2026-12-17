# Hoist v2 operations and migration

Hoist v2 is the stable Go release. The Bash v1 updater cannot install Go binaries. **Treat a normal invocation as a live update.** Keep it off production schedules until isolated Compose tests and an upgrade and downgrade rehearsal pass for your environment. Use a dedicated Docker context that targets a disposable daemon, test credentials and a copy of the intended configuration. Confirm the endpoint before testing.

## Upgrading to v2.1

Keep the v2.0 config in place until every scheduled account reports v2.1 or newer with `hoist --version`. Older binaries reject unknown settings before they can run `--update`. If that happens, comment out the new keys, check the file with `hoist --check-config`, then upgrade. Keep the old config for rollback. Version 2.1 identifies unknown setting names and line numbers without printing their values.

### Temporary holds

Run these commands as the account that owns the schedule. Use the same Docker context and state directory.

```sh
hoist --hold plex --for 24h
hoist --explain
hoist --unhold media/plex
```

Use a unique running Compose service name or qualify it as `project/service`. A hold applies to all replicas of the service in that project and working directory. It persists in `holds.json` across restarts. Choose a positive duration up to 8760h, such as `30m` or `1h30m`. Repeating the command replaces the expiry. Hoist resumes eligibility on the first run at or after expiry.

A held service shows as `paused` with its UTC expiry. Hoist skips registry checks and pulls for that service, blocks manual retries and rollbacks, and prevents its selected update group from deploying. Other group members can still pull. Clearing the hold leaves the Compose `pause_until` label intact. Older versions ignore CLI holds.

### Unattended runs

- Set `MIN_FREE_SPACE_MB=2048` to require 2,048 MB available before each image pull. The default is zero, which disables this check. Use `hoist --doctor` to verify it. A low reading, a remote endpoint or an inaccessible Docker data directory blocks the pull. Use this only with a local Unix socket where DockerRootDir is visible on the same filesystem as the image data. VM-backed Docker, forwarded sockets and separate containerd storage can give misleading readings. This threshold reserves no space. Allow room for decompression and simultaneous pulls.
- `MAX_UPDATES_PER_RUN=5` caps service deployments per invocation. Groups must fit together. `MAX_CONSECUTIVE_FAILURES=2` serializes deployments and stops further deployments after two consecutive deployment failures. Both default to zero. Each scheduled account has its own limits.
- With a shared config, `UPDATE_CHECK_UID=0` assigns automatic release checks to root. Root must actually run Hoist. Use `DISCORD_ACCOUNT=auto` to identify the account in Discord footers. Each account keeps private state. When only some release destinations succeed, retries skip those already delivered.

### Investigating Compose drift

Use `hoist --explain --verbose` to identify the project, ordered files and affected service. Run Compose from the original working directory with the same project, files, profiles and environment. Use `docker compose config --services` for a missing service, `docker compose config --images` for a changed image, or `docker compose config --hash SERVICE` for a changed hash. Hoist reports differing Compose versions when available. A hash alone cannot identify which field changed. Restore the original inputs or review and deploy the intended Compose changes, then rerun `hoist --dry-run`.

## v2 command guide

Hoist v2 addresses [release audit findings](v2-release-audit.md) in notifications, recovery and installation. Run `hoist --version` first.

| Command | Behavior |
| --- | --- |
| `hoist --doctor` | Read-only checks for Docker and Compose, projects, state, config permissions, recovery, health and scheduling. Errors exit 1. |
| `hoist --show-config` | Effective settings with global destinations, tokens and heartbeat URL redacted. Paths and project names can still be sensitive. |
| `hoist --list --verbose` | Service table with running replica count, version and health, plus short IDs, ordered files, active channel names and last delivered image. |
| `hoist --explain` | Offline selection and policy reasons using local Docker data. Candidate-dependent checks remain pending. |
| `hoist --check --json` | Contact registries to compare image config IDs using manifest metadata. No layer pulls, login, deployment, hooks, pruning or notification. Unknown comparisons exit 1. |
| `hoist --dry-run` | Report readiness after local Compose checks without contacting registries or changing state. |
| `hoist --verbose` | **Live** run with progress and operation timings. |
| `hoist --quiet` | **Live** run reporting changes, warnings and errors. |

`--json` writes one JSON document for service operations. Check the process exit code and stderr for startup failures. The `services` array uses stable status codes, durations in milliseconds and a per-service reason where available. Terminal colors are automatic. Use `NO_COLOR` or `--no-color` to disable them. File logging uses `LOG_FILE`, `LOG_FORMAT=text|json` and `LOG_LEVEL=debug|info|warn|error`. Keep the log private.

Human output falls back to the first 12 characters of the running image ID when version metadata is missing. JSON retains full IDs. Verbose lists report effective channels after global defaults, service overrides and disabled policies. They do not test delivery. Terminal progress is transient. Use `--verbose` for persistent timing lines and registry lookup methods.

`--check` respects `PARALLEL` and shares identical lookups within a run by image reference, running image ID and authentication file. For eligible Docker Hub and GHCR tags and SHA256 pins, Hoist requests the matching platform directly over HTTPS. Hoist checks the target registry in the default `~/.docker/config.json`. An unrelated login does not disable anonymous lookups. Supported inline username and password or access token credentials go only to the matching fixed token endpoint. The resulting bearer token is used for manifest requests. Redirects are refused.

For digest pins, Hoist verifies the raw manifest against the requested digest before using it. For an image index it also verifies the child manifest for the running platform. An up-to-date pin only confirms the pinned content. It does not track a moving tag.

The additional HTTPS path is limited to public images under `docker.stirlingpdf.com/stirlingtools/`. It requests an anonymous pull token from the fixed Docker Hub token endpoint. It never uses a stored login on this path. Matching custom registry credentials defer to Docker. Other custom hosts also use Docker.

A credential store, matching credential helper, ambiguous credentials, explicit service auth file, custom context or Docker binary, registry mirrors and unsupported registries use Docker CLI manifest inspection. Failed direct checks also fall back to Docker. Use `hoist --check --verbose` to see the method and fallback reason. An HTTPS line followed by a Docker CLI line means Docker handled the final comparison. No layers are downloaded. Compare serial and concurrent timings on the same host because registry and network delays vary.

### Readiness and scheduling

`--doctor`, `--explain`, `--dry-run` and `--check` run local Compose preflight for selected services. A build definition with no image reference is skipped (`local_build`). An explicit image still requires normal validation. Image or hash drift blocks deployment. Compare the tracked reference with the resolved one, verify the original files, profiles, environment and Compose version, and reconcile changes before retrying. Hoist never rebuilds local services. A blocked or build-only member holds its update group.

In JSON previews, `ready` means local checks passed. Live image selection, suppression and health checks can still prevent a change. A blocked preflight returns exit 1 in checks, previews and live runs. Doctor reports preflight warnings separately from installation errors. A failed attempted update remains `update_failed`. The `hoist_updates_blocked` gauge excludes failed deployments.

Dry runs show readiness by default. Add `--verbose` for preflight details. Human-readable service errors appear once on stderr. JSON still reports per-service reasons and overall errors. Doctor groups services using the implicit disabled rollback policy into one warning. An explicit `ROLLBACK_DEFAULT=false` or a false rollback label leaves the disabled status visible without a policy warning. Missing health checks still generate warnings.

Doctor reports possible duplicate runs when it finds multiple direct Hoist entries in `/etc/cron.d/hoist` or active Hoist systemd timers, including a combination of both. It does not verify cron daemon activity or search arbitrary scripts and personal crontabs.

### Fleet performance

Within one project preflight batch, services sharing a working directory, ordered Compose files and environment files reuse resolved image and build metadata. Each service still checks its configuration hash, image and replica IDs. The cache ends with the batch. Pinned overrides also require a fresh underlying image check before stop or deploy.

`PARALLEL` caps concurrent workers across pulls and deployment. Optional `PULL_PARALLEL` and `DEPLOY_PARALLEL` lower the corresponding limit. Zero inherits the total limit. After preflight, independent deployments can overlap downloads. Members of an update group wait for all its candidate decisions, and deployment within a project remains serialized. Identical image references share a pull only with the same platform and authentication file.

Service summaries count all discovered services before name filters. Among the remaining services, those with update or notification enabled are selected. A checked service reached a registry comparison or live pull, including failed attempts and services sharing a lookup. Local builds and preflight blocks count as selected but do not reach the registry. The disabled count covers services with both labels off or absent. Use `--explain` or `--json` to see disabled rows individually. JSON includes a `summary` object and per-service `checked` flag. The live metrics `hoist_services_checked` and `hoist_containers_discovered` now follow these definitions.

Interactive progress identifies the oldest operation after five seconds. Noninteractive runs report progress every 15 seconds unless quiet or JSON output is requested. Verbose output lists up to three slowest operations. When a direct check falls back, the final method is shown with the full lookup duration, including the direct attempt. Phase times show active wall time per phase. Concurrent operations in the same phase count once and different phases can overlap. See `phase_ms` in JSON and the [notification guide](notifications-v2.md) for delivery counts. Limit large previews with `--only` and include every replica of each selected service.

### Read-only v2 smoke test

Run in Bash or Zsh. Registry checks count toward registry limits. Review project names, paths, image references and error messages before sharing. This command does not send notifications, apply changes or migrate state.

```sh
( h() { printf '\n$ hoist %s\n' "$*"; command hoist "$@" 2>&1; printf 'exit=%s\n' "$?"; }; h --version; h --check-config; h --pending --verbose; h --doctor --parallel 4; h --explain --parallel 4; h --dry-run --parallel 4; h --check --parallel 4 --verbose )
```

For Prometheus, set `METRICS_FILE` to a dedicated path such as `/var/lib/node_exporter/textfile_collector/hoist.prom`. Create the parent directory with write permission for Hoist. Each live fleet run replaces this file atomically. The gauges cover the last run's success, duration, checked services and discovered containers, deployments, failures and rollbacks. They are per-run values, not cumulative totals. Diagnostics do not write metrics.

### Unattended runs

If root runs Hoist regularly and several rootless Docker accounts use the
same `/etc/hoist/hoist.conf`, set these options once in that file. Upgrade
all participating binaries before adding new keys. Older versions reject
unknown settings.

```ini
UPDATE_CHECK=notify
UPDATE_CHECK_UID=0
DISCORD_ACCOUNT=auto
MAX_UPDATES_PER_RUN=5
MAX_CONSECUTIVE_FAILURES=2
```

Root checks for Hoist releases. Other accounts keep updating their own
services and sending container alerts. `DISCORD_ACCOUNT=auto` includes the
sending username on Discord. Omit it to keep login names private.
Leave `CACHE_LOCATION` unset so each account keeps private state. Anyone
who can read the shared configuration can read its webhook credentials.

Run `hoist --doctor` as each account to see which UID handles release checks.
Use a different numeric UID for another scheduled account, or omit
`UPDATE_CHECK_UID` for per-account checks. `UPDATE_CHECK=off` disables
automatic checks for everyone. Explicit `--update` still works with
installation permissions.

Hoist remembers release alerts in `release-v2.json` within each cache.
After a partial delivery, the next live check retries failed destinations
and skips successful ones for that version and endpoint. A forced refresh
preserves this record. Separate or cleared caches can still send duplicates.
Use `--doctor` to check for duplicate schedules and compare `CACHE_LOCATION`
in `--show-config` under each scheduled account.

Two optional limits apply to live service updates. Both default to zero
(disabled) and reset each run. Manual retries and rollbacks remain available.

- `MAX_UPDATES_PER_RUN=5` reserves up to five service deployments in readiness
  order. Replicas count once. A group that cannot fit is deferred as
  `update_limit`. Size the cap for the largest group or it may never run.
  Failed attempts and unused slots in an aborted group remain reserved.
- `MAX_CONSECUTIVE_FAILURES=2` serializes deployments while allowing parallel
  pulls. After two consecutive deployment failures, remaining eligible services
  report `circuit_open`. A successful update resets the count. A failed update
  counts even when rollback succeeds. Preflight and pull errors do not count.

### Safety settings

```yaml
labels:
  com.sumguy.hoist.update: "true"
  com.sumguy.hoist.min_age: "24h"
  com.sumguy.hoist.cooldown: "12h"
  com.sumguy.hoist.healthcheck.stabilize: "30s"
```

Hoist refuses already unhealthy services by default. Set `BLOCK_UNHEALTHY=false` only if automatic replacement is intended during an outage. The duration settings above override `MIN_AGE`, `COOLDOWN` and `HEALTHCHECK_STABILIZE`. Each defaults to zero. Use hours, minutes or seconds, up to 8760 hours. Minimum age starts when Hoist first observes an eligible candidate in a live run. It cannot infer the original registry publication time. Cooldown begins at the most recent successful deployment. Stabilization checks every replica and restarts the window if a replica restarts or changes. Without a Docker health check, Hoist can verify only that it remains running.

A held member blocks the rest of its update group. [Rolling deployment](rolling.md) remains unsupported. Hoist rejects rolling requests to avoid unexpected simultaneous downtime.

Use [service recovery](recovery-v2.md) for `--history`, `--rollback` and `--retry`. See [notifications](notifications-v2.md) for channel policies, test sends and delivery retries. See [verification](verification.md) for native builds, fuzz tests, benchmarks, SBOMs and attestations.

## Try v2 alongside v1

1. Save the current executable, config, schedule and private state. Record the Docker endpoint, project names, Compose files and environment used to create the services. Keep v1's Bash and jq dependencies available for downgrade.
2. Build a separate executable from this checkout with Go, or install a published v2 tag into a separate directory. Runtime requires Docker CLI and the Compose plugin. The bootstrap installer also uses Bash, curl and sha256sum or shasum.
3. Prepare a separate config file. Set `UPDATE_CHECK=off` and `PRUNE_IMAGES=false` for the rehearsal. Use a private persistent directory for `CACHE_LOCATION`. Disable any existing schedule before live testing. Never run both versions live against one fleet.

From a source checkout, the following commands create a private preview directory and validate a fresh configuration.

```bash
preview=$(mktemp -d)
go build -o "$preview/hoist" ./cmd/hoist
install -m 0600 hoist.conf.example "$preview/hoist.conf"
printf '\nUPDATE_CHECK=off\nPRUNE_IMAGES=false\n' >> "$preview/hoist.conf"
"$preview/hoist" --version
"$preview/hoist" --check-config --config "$preview/hoist.conf"
```

For a published release, use the v2-aware installer from this checkout. The example pins the first stable Go release.

```bash
HOIST_VERSION=v2.0.0 HOIST_NONINTERACTIVE=1 \
  INSTALL_DIR="$HOME/.local/hoist-v2/bin" CONFIG_DIR="$HOME/.config/hoist-v2" \
  bash ./install.sh
```

The installer selects `hoist-<os>-<arch>` for Linux or macOS on amd64 or arm64, verifies its SHA256 and version, and checks existing config files before replacing an executable. It seeds a missing config with mode 0600 when the release includes an example. If a binary already exists at the install path, a v2 install saves it as `hoist.previous`. A subsequent installation can overwrite that backup. Keep a separate copy of v1. For a custom `CONFIG_DIR`, interactive Go schedule setup passes that directory’s `hoist.conf` explicitly. An explicit `HOIST_CONFIG` takes precedence.

## Migrate configuration and preview

The first config found wins in this order — `--config PATH`, `HOIST_CONFIG`, `hoist.conf` beside the executable, then `/etc/hoist/hoist.conf`. Explicit paths must be readable. A custom installer `CONFIG_DIR` does not add another search path. Pass it explicitly to both the CLI and scheduler. CLI settings take precedence over the file.

Use one assignment per line. Use single quotes for literal tokens and double quotes for environment references. Replace shell commands, functions, `export` statements and computed defaults with concrete values or environment variables defined for the scheduled process. Missing variables and unsupported assignments fail validation. Keep the file readable only by the intended account and restrict who can modify it.

```ini
CACHE_LOCATION="${HOME}/.local/state/hoist"
OPERATION_TIMEOUT=600
PARALLEL=2
UPDATE_CHECK=off
PRUNE_IMAGES=false
```

After adapting a copy of the v1 config, run these checks as the account that will run Hoist.

```bash
bin="$HOME/.local/hoist-v2/bin/hoist"
conf="$HOME/.config/hoist-v2/hoist.conf"
"$bin" --config "$conf" --check-config
"$bin" --config "$conf" --list
"$bin" --config "$conf" --dry-run
```

The verbose list shows running containers and the last acknowledged notification digest. Dry-run reports eligibility without pulling. It cannot prove image availability, deployment success or rollback. Check the result with your normal `--tag`, `--only` and `--exclude` selectors. Keep all replicas of a service together. Test a live run only on the isolated daemon. Inspect [scheduled command generation](scheduling.md) before switching schedules.

## What changes during a live run

- Hoist discovers running containers. The update unit is a Compose project, working directory and service. The account must have local access to the original ordered Compose files and interpolation inputs, even for a remote daemon. Missing files, changed configuration, inconsistent replicas or a partial replica selection can block deployment. Reconcile the project with its normal deployment process before retrying.
- Preflight checks selected members of a group before making changes. A pause, constraint hold or failed check can block siblings. A failure during deployment stops subsequent changes in that group. Earlier successful changes remain in place.
- Hoist evaluates the pulled image, deploys by image ID with an override, preserves scale and checks replica IDs and running state. It avoids rebuilding, pulling again or recreating dependencies. Set `com.sumguy.hoist.healthcheck.wait=true` to wait for every replica's health check. Without a Docker health check, running state is the best available signal. The default service deadline is 120 seconds, polled every two seconds.
- Rollback is opt-in through `com.sumguy.hoist.rollback=true` or `ROLLBACK_DEFAULT=true`. It requires the prior image and verifies recovery. Even a successful rollback leaves the failed update visible. Image rollback cannot undo database migrations, volume changes or external side effects.
- `PRUNE_IMAGES` defaults to false. Explicitly enabling it can remove dangling images across the daemon, including images unrelated to a filtered run. Check existing files when upgrading from RC1.

## Hooks and trust

Only manage projects whose labels, files and hooks you trust. Hook labels name programs on the Hoist host that run as the Hoist account. Supply an absolute executable path and whitespace-separated arguments. Use a wrapper script for quoting, spaces, pipelines or redirection.

The update hook runs after stopping the service and before recreation. A failed stop or nonzero hook exit prevents deployment. After a failed hook Hoist attempts to restart the stopped service. Use idempotent hooks and preserve independent migration logs. `OPERATION_TIMEOUT` defaults to 600 seconds per Docker command or update hook. The notification hook uses `CURL_TIMEOUT`, default 30 seconds.

Both hook types receive `HOIST_CONTAINER`, `HOIST_IMAGE`, `HOIST_COMPOSE_SERVICE`, `HOIST_COMPOSE_WORKDIR` and the `HOIST_OLD_` and `HOIST_NEW_` variants of `IMAGE_ID`, `VERSION` and `REVISION`. Image IDs omit the `sha256:` prefix. The named container represents the service.

## Recover after interruption

Since RC3, the state directory defaults to `/var/lib/hoist` for root and `$XDG_STATE_HOME/hoist` or `$HOME/.local/state/hoist` for other users. See [state migration](recovery-v2.md#upgrading-to-rc3) before upgrading. Explicit paths must be absolute, owned by the running account and mode 0700. Use a separate directory per daemon. The live run holds `hoist.lock`. Never unlink a held lock to start another run.

| File | What to check |
| --- | --- |
| `service-<key>.json` | Service-specific phase, previous ID and candidate ID. A record can block another change. |
| `delivery-v2.json` | Pending notifications and deduplication state. Keep private even though route credentials are omitted. |
| `release-v2.json` | Release check time, latest version and the version already announced. |

For an interrupted hook, deployment or rollback, pause the schedule and verify that no worker or daemon operation is still changing the service. Use the exact filename in the error. Compare the stored IDs against **all** replicas, including stopped containers. Check hook logs and application data before deciding whether a migration completed. Restore or finish the service manually when needed. Only after confirming consistency and that replay is safe, move the affected record to a private backup outside the cache and repeat the preview. Never clear the entire directory to bypass a blocked service.

A `known_bad` record follows a detected unhealthy candidate and verified rollback. The same candidate remains suppressed and the run reports failure. A new candidate can proceed through preflight. Use `hoist --retry project/service` after correcting the underlying cause. See [service recovery](recovery-v2.md) for manual rollback and retry safeguards.

## Delivery and release checks

Enable `com.sumguy.hoist.notify=true` on services that should notify. Global routes cover Discord, Slack, generic JSON, Telegram, Gotify, ntfy, Teams and Matrix. For label-specified ntfy or Matrix endpoints supply the matching bearer token in labels when required. Hoist does not forward the global token to an endpoint supplied by a label. Webhooks reject redirects. Use the final URL.

Rollups use the global destination for listed channels when configured. Discord splits long summaries into separately acknowledged messages and separates queued events from current ones. Acknowledgement is per destination. A later run can retry a failed delivery even when the image is already deployed. A crash after acceptance but before local acknowledgement can cause a duplicate. A changed endpoint or credential may leave the original route unavailable. Inspect the journal and reconcile missing messages before retiring credentials. Never share journal contents publicly.

When configured, Healthchecks.io receives a start ping and a success or failure ping for a live run inside the maintenance window. Outside that window, Hoist skips service updates and sends only a success ping. Delivery failures are reported separately from deployment status.

Hoist release checks happen before the maintenance window check, so the window does not prevent an unattended executable replacement. `UPDATE_CHECK=notify` checks the latest GitHub release and announces newer versions through configured Discord, Slack and generic webhooks. `update` also allows unattended replacement. The default check cache lasts six hours. `--force-update-check` refreshes it and `--update` explicitly checks for an upgrade. Use a pinned installer tag to select a prerelease.

Before asking for confirmation, `hoist --update` shows full notes for the three newest stable releases since your installed version, then titles for earlier releases in that range, newest first. `--update --force` shows the same notes and skips confirmation. If GitHub history is unavailable, the update can still proceed.

## Downgrade

Stop the v2 schedule and wait for active work to finish. Reconcile any interrupted service records and pending hooks before restarting v1. Restore the saved executable, original v1 config and scheduler files together. Confirm `hoist --version`, the Docker target and the selected account before enabling exactly one schedule. Keep v2 state for investigation. Switching binaries does not restore container images or application data, and separate v1 and v2 notification histories can cause repeat messages.
