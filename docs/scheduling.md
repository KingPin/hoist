# Scheduling Hoist v2

A scheduled invocation runs live. Follow the [v2 migration checks](v2-operations.md) before installing a schedule. Stop any existing v1 timer or cron entry first. Switching binaries changes what an existing schedule executes at the next tick.

## Preview a Linux schedule

Run the installed executable by its permanent path. The generated command uses that path. Previewing a temporary build with `go run` will show a temporary executable path.

```bash
hoist --config /etc/hoist/hoist.conf --tag production \
  --cron print --scope system --backend systemd --user root --schedule hourly
```

Inspect the generated command, configuration path and container filters. Use `--only` and `--exclude` for complete services. If you change selectors or paths, print the schedule again and reinstall as needed. For an existing system service, confirm that the selected account can read the config, access Docker and write its own private cache. Scheduled processes have a different environment from interactive shells. Ensure every variable referenced in the config is available.

| Command | Result |
| --- | --- |
| `hoist --cron` | Interactive menu to install, remove, print, check status or cancel |
| `hoist --cron install` | Prompt for missing settings and write the schedule |
| `hoist --cron install --dry-run` | Preview install without writing files |
| `hoist --cron status` | Show managed files, exit 1 when none are found |
| `hoist --cron remove --scope user` | Remove the managed user timer and service |
| `hoist --cron remove --scope system --backend cron` | Remove the managed cron file |

A bare `--cron remove` checks both scopes and both backends. Restrict removal with the appropriate scope and backend. Reinstalling replaces the selected managed files. Check for duplicate schedules after changing backend. Hoist refuses to overwrite unmanaged files or symlinks at its target paths. Managed files start with `# Managed by hoist --cron install`.

### Schedule presets

| Preset | cron expression | systemd `OnCalendar` |
|---|---|---|
| `30min` | `*/30 * * * *` | `*:0/30` |
| `hourly` | `0 * * * *` | `hourly` |
| `6hourly` | `0 */6 * * *` | `0/6:00:00` |
| `daily` | `0 3 * * *` | `*-*-* 03:00:00` |
| `weekly` | `0 3 * * 0` | `Sun *-*-* 03:00:00` |

For a custom schedule, quote one five-field cron expression or one systemd calendar expression. Custom systemd expressions require `systemd-analyze calendar`. Prefer a preset when moving between backends.

## System schedules on Linux

Use one backend per fleet. For unattended installation specify the scope, backend, user and schedule. A non-root caller needs sudo for system writes. Hoist warns if a non-root system user lacks Docker group membership. Check actual Docker access as that user.

For a systemd timer, install after reviewing the preview above.

```bash
hoist --config /etc/hoist/hoist.conf --tag production \
  --cron install --scope system --backend systemd --user root --schedule hourly
systemctl list-timers hoist.timer
systemctl status hoist.service
journalctl -u hoist.service
```

Hoist writes `hoist.service` and `hoist.timer` under `/etc/systemd/system`, reloads systemd and enables the timer with `--now`. The timer uses `Persistent=true`. A missed run can therefore start after downtime.

For cron, preview the equivalent job with this command.

```bash
hoist --config /etc/hoist/hoist.conf --tag production \
  --cron print --scope system --backend cron --user root --schedule hourly
```

Replace `print` with `install` to write `/etc/cron.d/hoist`. The cron entry runs under `/bin/sh`. A root job appends output to `/var/log/hoist.log`. For other accounts, configure a writable `LOG_FILE` or use cron's output handling.

## User timers and rootless Docker

User scope requires a working systemd user manager. Hoist writes under `$XDG_CONFIG_HOME/systemd/user` (normally `~/.config/systemd/user`) and uses `systemctl --user`. The timer runs as the installing account. To run while logged out, consider enabling lingering for that account.

```bash
hoist --config "$HOME/.config/hoist/hoist.conf" \
  --cron print --scope user --schedule hourly \
  --docker-host "unix:///run/user/$(id -u)/docker.sock"
```

Use `--docker-host` to pin a socket explicitly in the user service. Otherwise, when the shell supplies `DOCKER_HOST` and the user manager lacks one, Hoist includes the shell value. Verify the Docker context and socket before replacing `print` with `install`. Check the result with `systemctl --user list-timers hoist.timer` and `journalctl --user -u hoist.service`.

## macOS launchd

Use a LaunchAgent for the signed-in user. Hoist does not generate macOS schedules. Replace `yourname` and check the executable, Docker, log and config paths. Save the following as `~/Library/LaunchAgents/com.sumguy.hoist.plist`. A v1 plist that invokes Bash must be changed to execute the v2 binary directly.

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
  "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>com.sumguy.hoist</string>

    <key>ProgramArguments</key>
    <array>
        <string>/usr/local/bin/hoist</string>
        <string>--config</string>
        <string>/etc/hoist/hoist.conf</string>
    </array>

    <key>StartCalendarInterval</key>
    <dict>
        <key>Minute</key>
        <integer>0</integer>
    </dict>

    <key>StandardOutPath</key>
    <string>/Users/yourname/Library/Logs/hoist.log</string>
    <key>StandardErrorPath</key>
    <string>/Users/yourname/Library/Logs/hoist.log</string>

    <key>EnvironmentVariables</key>
    <dict>
        <key>PATH</key>
        <string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
    </dict>
</dict>
</plist>
```

Check the plist before loading it.

```bash
plutil -lint ~/Library/LaunchAgents/com.sumguy.hoist.plist
launchctl bootstrap "gui/$(id -u)" ~/Library/LaunchAgents/com.sumguy.hoist.plist
launchctl print "gui/$(id -u)/com.sumguy.hoist"
```

To stop scheduling, run `launchctl bootout "gui/$(id -u)/com.sumguy.hoist"` and move the plist outside `~/Library/LaunchAgents` before logging back in.
