# Hoist v2 service recovery

Use a separate persistent `CACHE_LOCATION` for each Docker daemon. The directory must belong to the account running Hoist and have mode 0700.

## Upgrading to RC3

With no explicit `CACHE_LOCATION`, root uses `/var/lib/hoist`. Other users get `$XDG_STATE_HOME/hoist` when that variable is absolute, otherwise `$HOME/.local/state/hoist`. Keep the same environment for scheduled and interactive runs. An explicit path still wins, including `CACHE_LOCATION=/tmp`, which retains the per-user temporary directory and risks data loss during cleanup.

Stop older schedules before upgrading. When the old default `/tmp/hoist-<uid>` exists, read-only commands continue using it. The first command taking the run lock copies recovery records, history, pending deliveries and release metadata into a private staging directory. Hoist locks the old and new directories through that run and publishes the new directory with one rename. The old files stay in place as a snapshot. Keep the new directory's `.migrated-v2` marker so stale records will never be imported again.

Leave the destination absent for automatic migration. If both paths exist without a migration marker, Hoist stops. Review both sets of recovery records and explicitly set `CACHE_LOCATION` to the authoritative directory before resuming. If downgrading, point the older binary at the current records after checking format compatibility. Never run two versions against the same fleet.

## Inspect a deployment

```sh
hoist --history
hoist --history --only home/syncthing
hoist --history --json
```

History is local to the configured cache. Each service keeps its last 100 recorded attempts in `history-<key>.json`. The key includes the Compose project, working directory and service. The command lists recent attempts first. Entries can include the previous and candidate IDs, OCI versions, duration, health result, recovery outcome and failure reason. Routine unchanged checks and policy holds do not fill the history. Protect these records as operational data.

## Keep previous images

RC2 uses these defaults.

```ini
PRUNE_IMAGES=false
KEEP_PREVIOUS_IMAGES=2
IMAGE_RETENTION_DAYS=7
```

Before changing a service, Hoist creates a local `hoist-retained:<hash>` tag for the current image. Reserve that namespace for Hoist. If a tag already refers to a different image, Hoist refuses to overwrite it. These tags consume local storage and do not back up volumes or databases.

Hoist releases old references when it processes the service successfully. A reference is eligible for removal when it exceeds **either** the count limit or the age limit. Cleanup can lag for inactive, removed or failing services. Hoist only releases its recorded tags after checking the image ID. Docker may retain data still used by other tags or containers.

- `KEEP_PREVIOUS_IMAGES=0` disables new retention and makes existing retained references eligible for cleanup.
- `IMAGE_RETENTION_DAYS=0` disables age expiry. The count limit still applies.
- An explicit `PRUNE_IMAGES=true` in an existing config continues to enable **daemon-wide** dangling image pruning. Omit it or set it to false to limit cleanup to Hoist-managed references.

Keeping two images does not provide arbitrary history selection. Manual rollback targets the preceding image of the last matching successful deployment, and the exact image must still exist on that daemon.

## Roll back one service

Check the Docker context, stop scheduled changes and review the service history and application backups first. Use the Compose project and service names, even if a replica has a different container name.

```sh
hoist --history --only home/syncthing
hoist --rollback home/syncthing
```

The target must resolve to one update-enabled service. Do not combine rollback or retry with selection filters. Confirm interactively, or add `--force` for an intentional unattended operation. The flag skips the prompt only. A manual operation is live and cannot be combined with `--dry-run`.

Rollback verifies project inputs and matches the running image ID and tracked reference to the last successful deployment. It resolves the previous ID locally, skips the forward update hook, recreates the selected service and checks recovery across replicas. A successful rollback suppresses the displaced candidate to prevent a scheduled update from immediately undoing the change. An image rollback cannot reverse migrations, external effects or volume changes. A rollback that fails verification needs investigation before any further change.

## Retry a suppressed image

After correcting the underlying problem, inspect the service and confirm the candidate you want to retry.

```sh
hoist --retry home/syncthing
```

Retry requires a candidate matching the service's `known_bad` record. It pulls the tracked reference again and checks project identity, policies and group readiness. It can preflight other group members but only deploys the requested service. A different candidate requires normal evaluation. Retry can run the forward update hook again. Verify that repeating the hook is safe.

## Resolve interrupted work

If Hoist reports an interrupted hook, deployment or rollback, preserve the named `service-<key>.json` record. An unresolved operation can block live changes across the cache even when the affected service has no running replicas. Neither retry nor force authorizes replay of an uncertain operation.

Before running an update hook, Hoist records its intent and stops the replicas. If a stop command fails, Docker may already have stopped the attempted replica. Hoist tries to restart replicas it knows it stopped. History shows `stop_unverified` if the final state is uncertain or `rollback_failed` if the restart failed. In either case Hoist retains the hook record and skips the hook and deployment. Follow the same recovery steps even when the affected service has disappeared from the running container list.

1. Pause the schedule. Verify that no worker or Docker operation is still making changes.
2. Inspect **all replicas**, including stopped containers. Compare their image IDs with the previous and candidate IDs in the record.
3. Review hook logs, migrations and application data. Reconcile the service manually if needed.
4. Only after confirming consistency and safe replay, move that one record to a private backup outside the cache. Recheck with `--list` and `--dry-run` before resuming the schedule.

Keep the run lock and the rest of the cache intact. For failed webhook deliveries, use the [notification queue commands](notifications-v2.md).
