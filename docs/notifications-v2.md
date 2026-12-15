# Notification controls in Hoist v2

Enable `com.sumguy.hoist.notify=true` on a service and configure its destinations in a private `hoist.conf` or service labels. Label values take precedence for individual messages. Rollups use the global destination of each selected channel. A missing global destination falls back to individual delivery. Use [the v2 guide](v2-operations.md) for credential handling, hook trust and recovery.

## Test the route

```sh
hoist --test-notify generic
hoist --test-notify
```

These commands **send real test messages**. A named channel tests just that configured global destination. An explicit empty channel is rejected. Omitting the channel tests all configured global destinations, including those disabled for automatic delivery. No service labels, script hooks, recovery records or pending notifications participate. A failed endpoint or a missing requested destination returns an error. The test does not confirm receipt by a human.

## Filter automatic alerts

```ini
NOTIFY_FAILURES_ONLY=true
NOTIFY_RECOVERY=true
NOTIFY_COOLDOWN=30m
NOTIFY_POLICIES=slack:all,discord:failures,teams:off
```

The defaults are `false`, `false`, `0s` and an empty policy list. A channel can appear once. Valid names are `discord`, `generic`, `slack`, `telegram`, `gotify`, `ntfy`, `teams`, `matrix` and `script`. Policies override the global failure-only setting.

| Policy | Behavior |
| --- | --- |
| `all` | Send routine changes and failures. |
| `failures` | Report failed updates, including failures followed by rollback. |
| `off` | Disable new automatic messages and pause deliveries queued for that channel. |

With recovery enabled, both `all` and `failures` routes send `update_recovered` on the next successful update or confirmed unchanged result after a failure. This replaces the routine success message. An automatic rollback alone does not clear an incident. Hoist tracks incidents separately for each service and destination.

Cooldown uses a Go duration such as `15m`, `2h` or `0s`. It suppresses additional events of the same type for that service and destination during the interval after successful delivery. The first failure of an incident, recovery and retries bypass the cooldown. Suppressed events are not queued. Identical consecutive updates are still deduplicated independently. Failure-only and off policies also suppress release announcements on those channels. Heartbeats use separate settings.

Repeated blocks and failures are suppressed per service and destination while the image IDs, status, public reason and rollback outcome match. A changed reason or outcome can trigger a new alert, subject to the configured cooldown. A live run that confirms an unchanged healthy or running service clears a block silently. A later block can then alert again. Only failed deployments participate in failure recovery messages. Read-only checks and notification retries do not clear blocks.

RC6 and earlier stored no reason in the deduplication hash. The first matching event after upgrading establishes the reason without replaying the alert. A reason change before that first observation may therefore go unreported. Existing queued events remain eligible for retry.

## Inspect or retry pending messages

```sh
hoist --pending
hoist --pending --json
hoist --retry-notify
```

`hoist --pending --verbose` compares queued routes with current service labels, destinations and policies. It shows matched, matched (rollup), disabled or unavailable without sending anything or modifying the journal. A match confirms routing only.

Inspection reports the container, channel, event type and new image ID without printing webhook URLs or tokens. A message queued by RC1 can show an unknown channel. Explicit retry resolves routes using current settings and service labels. It creates no new update events. Retrying a queued script runs the configured notification hook again, so make it idempotent.

Hoist stores pending messages in `delivery-v2.json` under `CACHE_LOCATION`. Keep that directory private and persistent. A failed recipient does not cause successful recipients to receive duplicates on the next run. A crash between remote acceptance and local acknowledgement can still repeat a delivery. Failures block later messages on the same route during that attempt, so a recovery cannot overtake a failed alert.

Switching rollup mode in RC4 preserves queued messages when the service, endpoint, credentials and room still match. Changing the recipient or credentials can strand pending messages. Hoist reports a missing destination and keeps messages bound to the original recipient. Restore the matching route only if it is still trusted. Disabled policies leave matching messages in the journal until allowed again.

## Message details

Individual service notifications include project, service, versions, replica count, health, duration and recovery details when available. RC5 includes a brief reason for newly blocked or failed operations. It avoids raw Docker output, hook commands and file paths. Earlier queued events may lack a reason. The generic webhook keeps its existing image fields and adds optional `failure`, `host`, `project`, `service`, `replicas`, `health`, `duration_ms`, `recovery`, `rollback_available` and `release_url` fields. Consumers should accept additional fields and the new event types `notification_test` and `update_recovered`. Hoist links to the GitHub releases index only when the OCI source matches the GitHub owner and repository of a `ghcr.io/owner/repository` image. It does not infer a release tag from a version string.

## Discord account names

When several rootless Docker accounts share a Discord channel, set
`DISCORD_ACCOUNT=auto` in each account’s configuration. Hoist appends the
effective Unix username to the footer, for example **Powered by Hoist • node • media**.
If lookup fails, Hoist uses the numeric UID. This identifies the account
sending the message, even when Docker targets a remote daemon.

Use an alias such as `DISCORD_ACCOUNT=media` to keep the login name private.
Omit the setting to show only the host. The suffix appears on all Discord
destinations, including service-specific webhooks, summaries, retries, tests
and Hoist release alerts. Other channels are unchanged. See the
[unattended run settings](v2-operations.md#unattended-runs) to designate one
account for release checks while keeping each account’s state separate.

## Discord delivery and rate limits

RC4 shares a Discord webhook's pacing across services in the same delivery pass. It honors [Discord retry and reset delays](https://docs.discord.com/developers/topics/rate-limits), including global limits. An HTTP 429 allows two retries. Without a usable delay the retries wait one and two seconds. The entire pass has 30 seconds of waiting time in addition to HTTP request timeouts. If the requested delay exceeds the budget or the retries fail, outstanding events stay queued. No other delivery error triggers an immediate retry.

For larger fleets using one trusted global Discord webhook, these settings combine messages into a summary. RC5 groups entries by outcome and shows counts per message. It prefers version changes and falls back to short image IDs. Messages marked **Queued** describe events saved during a previous run. Hoist sends them separately from new events.

Discord summaries that exceed one embed split at event boundaries. Each accepted page is acknowledged in the journal before sending the next. If a page fails, the failed and remaining pages stay pending. A retry resumes with those events. Other channels retain their existing summary limits.

```ini
WEBHOOK_ROLLUP=true
WEBHOOK_ROLLUP_CHANNELS=discord
```

`delivered` and `pending` count individual channel events, including those represented in a summary. `notified` counts services with at least one delivery in this pass and no remaining queued events. `rate_limited` includes channels that encountered throttling even when their retries succeeded.

Failed events are a subset of pending events. The `failed` count includes unavailable routes and batches that returned an error during this pass. Events held behind a failed batch or disabled by policy remain pending.
