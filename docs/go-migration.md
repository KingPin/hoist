# Hoist v2 migration to Go

Proposed scope for replacing the Bash application at v1.9.2 (`cc9bf56`). The local `docs/fix-list.md` defines the defects. This roadmap assigns all 25 items to milestones. Only the language choice is settled. The compatibility and release policies below are proposed defaults.

## Delivery order

| Milestone | Fixes | Evidence required to move on |
| --- | --- | --- |
| 1. Stabilize v1 and capture behavior | #1–8, #14, #17, #19–21 | Green Bats suite, CI and tag checks, executable fixtures for both implementations. Keep v1 as the working release. |
| 2. Read-only Go preview | #12, #15–17, #25 discovery | Compare list, status, eligibility, filters and errors with v1 against identical inputs. Prove no writes, logins, outbound notifications, updates or pruning. |
| 3. Controlled deployments | #7, #9, #12, #18, #22–25 | Demonstrate pinned deployment, group preflight, cancellation and verified recovery on an isolated Docker daemon. |
| 4. Operational parity | #10–11, #13, #16 | Exercise all channels, hook contracts, retries after restart, schedule generation and self-update failures with local fixtures. |
| 5. Opt-in cutover | #3, #8, #19–21 | Rehearse installation, upgrade and downgrade on supported platforms. Publish only after the acceptance checks pass and release is authorized. |

Keep the Go candidate alongside Bash until cutover. Never run both live against the same fleet. Use fake Docker for routine tests and a disposable daemon for destructive tests. No Docker SDK, database, resident service or new UI is required.

## User-visible decisions

- Ship one Go executable named `hoist`. Keep Docker and the Compose plugin, Docker contexts, `DOCKER_HOST`, `DOCKER_BINARY`, hooks and existing scheduler backends. Retain the shell bootstrap installer. Remove the application's Bash, jq and curl dependencies.
- Keep existing flags, aliases, labels, Pullio fallback, hook environment, summaries and documented exit codes. Record every intentional difference in the shared test cases. A live invocation of the preview must fail clearly until the engine is enabled.
- Add `--config`. Discover the first config in this order — explicit flag, `HOIST_CONFIG`, beside the executable, then `/etc/hoist/hoist.conf`. Fail on an unreadable explicit choice. Flags override file values. Accept key/value assignments, comments, quotes and simple environment references. Reject executable shell syntax with a line number and no secret values. Require a successful preview before switching schedules.
- Treat the Compose project, working directory and service as the update unit. Preserve ordered Compose files. Refuse ambiguous inputs, inconsistent replicas and partial replica selection before mutation. A filter must never cause an excluded replica to be recreated.
- Preflight all selected group members before the first change. Block a group on failed or incomplete checks and policy holds. Serialize changes within a group and stop remaining work after a failure. Earlier successful services stay deployed. Rollback applies to the failing service only.
- Suppress repeated deployment of a verified unhealthy candidate after successful recovery. Keep reporting a failed run while blocked. Retry transient failures through fresh preflight. Never automatically repeat an interrupted migration hook with unknown effects.
- Retry failed deliveries per channel, including after a successful deployment. Preserve pending events independently of the running image. Report delivery failures separately from deployment status. Delivery may repeat after a crash between remote acceptance and local acknowledgement.
- Keep the v1 updater on v1. Old clients look for `hoist.sh` and its checksum. Use explicit v2 installation, never serve a binary under a script name. Preserve config, v1 state and the previous executable for downgrade. Separate v2 state can cause a one-time repeat notification. Downgrading the executable does not undo changes to services or data.

## Release blockers

Prove Compose can reproduce the selected project and pin both candidate and previous images without changing shared tags. Test locally built images, multiple files, missing interpolation inputs, scaled services, tag movement, interrupted deployment and rollback failure. If identity or recovery cannot be established, stop and report the service. Do not substitute a mutable tag.

Rehearse upgrading a scheduled v1 host, including legacy config rejection and rollback to its saved executable. Test existing v1 clients against the proposed release feed before making v2 the latest release. Keep v2 a prerelease until that path is safe.
