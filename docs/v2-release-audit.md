# Go v2 release audit

Reviewed against v2.0.0-rc.6. The fixes below ship in v2.0.0-rc.7. The v2.0.0 release carries these fixes forward without changing RC7 runtime behavior.

## Findings and regression coverage

| Area | Finding and action | Evidence |
| --- | --- | --- |
| Notifications | Unchanged image IDs could hide a different block or a recurring incident. Track the public reason and rollback outcome, clear resolved blocks and preserve queued deliveries. | [Lifecycle, cooldown and RC6 migration tests](../internal/notify/policy_test.go) |
| Hook recovery | A stop error could leave a replica stopped after Hoist cleared its recovery record. Preserve the record until an operator verifies the service. | [Docker stop tests](../internal/docker/deploy_test.go) and [engine restart tests](../internal/engine/run_test.go) |
| CLI | An explicit empty channel could send a test to every route. Reject both empty argument forms. | [Argument tests](../internal/config/config_test.go) |
| Scheduling | Interactive Go installation with a custom configuration directory could schedule the wrong config. Pin the chosen path in the scheduled command. | [Installer tests](../tests/install.bats) |
| Distribution | The default installer always requested the Bash asset. Resolve the stable tag once and select the correct asset family. Reject implicit replacement of a binary with a script. | [Installer tests](../tests/install.bats) and [v1 feed simulation](../tests/self_update_cache.bats) |

The installer rehearsal used temporary directories, the published v1.9.2 example configuration and the published RC6 executable. Go accepted the existing config and the saved previous executable reported v1.9.2. The schedule and downgrade tests use fixtures. No production schedules or daemons are required for these tests.

## Release and deployment checklist

- Review [interrupted work](recovery-v2.md#resolve-interrupted-work) before resuming any interrupted service. Rehearse a real update on a disposable or approved service, verify all replica IDs and health, then confirm a second run makes no changes.
- Verify an unattended run under the intended account, Docker context and config. Check for duplicate schedules and inspect notification delivery and the pending queue.
- Give each release a descriptive title in its annotated tag, for example `git tag -a v2.1.0 -m 'v2.1.0 — Temporary holds, disk checks and deployment limits'`. The workflow uses the first paragraph as the GitHub release title. Start it with the exact tag followed by ` — ` and a short summary. Keep that title when promoting the release.
- Keep the [release workflow](../.github/workflows/release.yml) prerelease safeguard in place for candidates. It marks **every** v2 tag as a prerelease. For stable, verify the exact final tag, binaries, checksums, inventory and provenance before explicitly promoting the approved release and checking the latest pointer.
- Update the version, installer examples and migration notes together. Rehearse the unpinned installer after promotion. Existing v1 self-updaters expect script assets and cannot migrate automatically. Use the [pinned Go installer and migration procedure](v2-operations.md#try-v2-alongside-v1).
