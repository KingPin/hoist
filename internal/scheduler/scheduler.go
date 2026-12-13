// Package scheduler manages Hoist-owned cron and systemd files.
package scheduler

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const marker = "# Managed by hoist --cron install"

var presets = map[string][2]string{
	"30min":   {"*/30 * * * *", "*:0/30"},
	"hourly":  {"0 * * * *", "hourly"},
	"6hourly": {"0 */6 * * *", "0/6:00:00"},
	"daily":   {"0 3 * * *", "*-*-* 03:00:00"},
	"weekly":  {"0 3 * * 0", "Sun *-*-* 03:00:00"},
}

func schedule(ctx context.Context, backend, s string) (string, error) {
	if s == "" {
		s = "hourly"
	}
	if p, ok := presets[s]; ok {
		if backend == "cron" {
			return p[0], nil
		}
		return p[1], nil
	}
	if backend == "systemd" {
		if err := exec.CommandContext(ctx, "systemd-analyze", "calendar", "--", s).Run(); err != nil {
			return "", fmt.Errorf("invalid OnCalendar or systemd-analyze unavailable: %w", err)
		}
		return s, nil
	}
	switch s {
	case "@reboot", "@yearly", "@annually", "@monthly", "@weekly", "@daily", "@midnight", "@hourly":
		return s, nil
	}
	fields := strings.Fields(s)
	if len(fields) != 5 {
		return "", errors.New("expected five cron fields")
	}
	for i, f := range fields {
		hi := []int{59, 23, 31, 12, 7}[i]
		names := []string{"", "", "", "JAN FEB MAR APR MAY JUN JUL AUG SEP OCT NOV DEC", "SUN MON TUE WED THU FRI SAT"}[i]
		for _, term := range strings.Split(f, ",") {
			rng, step, hasStep := strings.Cut(term, "/")
			if hasStep {
				n, err := strconv.ParseUint(step, 10, 32)
				if err != nil || n == 0 {
					return "", fmt.Errorf("invalid cron step %q", step)
				}
			}
			if rng == "*" {
				continue
			}
			ends := strings.Split(rng, "-")
			if len(ends) > 2 {
				return "", fmt.Errorf("invalid cron range %q", rng)
			}
			lo := []int{0, 0, 1, 1, 0}[i]
			for _, v := range ends {
				n, err := strconv.ParseUint(v, 10, 32)
				if err != nil {
					idx := slices.Index(strings.Fields(names), strings.ToUpper(v))
					if idx < 0 {
						return "", fmt.Errorf("invalid cron name %q", v)
					}
					if i == 3 {
						idx++
					}
					n = uint64(idx)
				}
				if int(n) < lo || int(n) > hi {
					return "", fmt.Errorf("out of range cron field %q", f)
				}
				lo = int(n)
			}
		}
	}
	return strings.Join(fields, " "), nil
}

func render(ctx context.Context, o map[string]string, bin, backend string, personal bool) ([]string, error) {
	args := []string{bin}
	for _, key := range []string{"CONFIG", "TAG", "ONLY", "EXCLUDE", "PARALLEL"} {
		if o[key] != "" {
			args = append(args, "--"+strings.ToLower(key), o[key])
		}
	}
	host := o["DOCKER_HOST"]
	if personal && host == "" {
		host = os.Getenv("DOCKER_HOST")
		if host != "" {
			env, err := exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Output()
			if err == nil && strings.Contains("\n"+string(env), "\nDOCKER_HOST=") {
				host = ""
			}
		}
	}
	name := o["USER"]
	if name == "" {
		name = "root"
	}
	for _, s := range append(args, host, o["SCHEDULE"], name) {
		if strings.ContainsAny(s, "\r\n\x00") {
			return nil, errors.New("multiline scheduler value")
		}
	}
	if !personal {
		if !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*\$?$`).MatchString(name) {
			return nil, errors.New("invalid username")
		}
		account, err := user.Lookup(name)
		if err != nil {
			return nil, err
		}
		if name != "root" {
			docker, _ := user.LookupGroup("docker")
			groups, _ := account.GroupIds()
			found := false
			for _, gid := range groups {
				if docker != nil && gid == docker.Gid {
					found = true
				}
			}
			if !found {
				fmt.Fprintf(os.Stderr, "Warning: %s is not in the docker group\n", name)
			}
		}
	}
	expr, err := schedule(ctx, backend, o["SCHEDULE"])
	if err != nil {
		return nil, err
	}
	if backend == "cron" {
		for i, s := range args {
			if strings.Contains(s, `\%`) {
				return nil, errors.New("backslash-percent is ambiguous in cron arguments")
			}
			args[i] = "'" + strings.NewReplacer("'", "'\\''", "%", "\\%").Replace(s) + "'"
		}
		line := expr + " " + name + " " + strings.Join(args, " ")
		if name == "root" {
			line += " >> /var/log/hoist.log 2>&1"
		}
		return []string{marker + "\nSHELL=/bin/sh\nPATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin\n" + line + "\n"}, nil
	}
	for i, s := range args {
		args[i] = strconv.Quote(strings.NewReplacer("%", "%%", "$", "$$").Replace(s))
	}
	unit := marker + "\n[Unit]\nDescription=Hoist container updates\n"
	if !personal {
		unit += "After=docker.service\nWants=docker.service\n"
	}
	unit += "\n[Service]\nType=oneshot\n"
	if !personal {
		unit += "User=" + name + "\n"
	} else if host != "" {
		unit += "Environment=" + strconv.Quote("DOCKER_HOST="+strings.ReplaceAll(host, "%", "%%")) + "\n"
	}
	unit += "ExecStart=" + strings.Join(args, " ") + "\n"
	timer := marker + "\n[Unit]\nDescription=Run Hoist on schedule\n\n[Timer]\nOnCalendar=" + expr + "\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"
	return []string{unit, timer}, nil
}

func manage(ctx context.Context, o map[string]string, backend string, personal bool) (bool, error) {
	action := o["CRON"]
	dry := o["DRY_RUN"] == "true"
	dir := "/etc/systemd/system"
	if personal {
		home, err := os.UserConfigDir()
		if err != nil {
			return false, err
		}
		if runtime.GOOS == "darwin" {
			return false, errors.New("use launchd as described in docs/scheduling.md")
		}
		dir = filepath.Join(home, "systemd/user")
	}
	paths := []string{filepath.Join(dir, "hoist.service"), filepath.Join(dir, "hoist.timer")}
	if backend == "cron" {
		paths = []string{"/etc/cron.d/hoist"}
	}
	var content []string
	if action == "install" || action == "print" {
		bin, err := os.Executable()
		if err != nil {
			return false, err
		}
		content, err = render(ctx, o, bin, backend, personal)
		if err != nil {
			return false, err
		}
		if dry || action == "print" {
			for i, p := range paths {
				fmt.Printf("# === %s ===\n%s", p, content[i])
			}
			return true, nil
		}
	}
	var existing []string
	for _, p := range paths {
		st, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		if !st.Mode().IsRegular() {
			return false, fmt.Errorf("refusing non-regular file %s", p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return false, err
		}
		first, _, _ := strings.Cut(string(b), "\n")
		if first != marker && !strings.HasPrefix(first, marker+" —") {
			if action == "status" {
				continue
			}
			return false, fmt.Errorf("refusing unmanaged file %s", p)
		}
		existing = append(existing, p)
		if action == "status" {
			fmt.Printf("%s\n%s", p, b)
		}
	}
	if action == "status" && len(existing) > 0 && backend == "systemd" {
		args := []string{"show", "hoist.timer", "--property=ActiveState,UnitFileState,NextElapseUSecRealtime,LastTriggerUSec"}
		if personal {
			args = append([]string{"--user"}, args...)
		}
		c := exec.CommandContext(ctx, "systemctl", args...)
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "Timer metadata unavailable:", err)
		}
	}
	if action == "status" || action == "remove" && len(existing) == 0 {
		return len(existing) > 0, nil
	}
	if dry {
		fmt.Println("Would remove", existing)
		return true, nil
	}
	run := func(stdin, cmd string, args ...string) error {
		if !personal && os.Geteuid() != 0 {
			args = append([]string{cmd}, args...)
			cmd = "sudo"
		}
		c := exec.CommandContext(ctx, cmd, args...)
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		c.Stdin = strings.NewReader(stdin)
		return c.Run()
	}
	ctl := func(args ...string) error {
		if personal {
			args = append([]string{"--user"}, args...)
		}
		return run("", "systemctl", args...)
	}
	if action == "remove" {
		if backend == "systemd" && existing[len(existing)-1] == paths[1] {
			if err := ctl("disable", "--now", "hoist.timer"); err != nil {
				return false, err
			}
		}
		if err := run("", "rm", append([]string{"--"}, existing...)...); err != nil {
			return false, err
		}
	} else {
		if personal {
			if err := exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Run(); err != nil {
				return false, fmt.Errorf("user systemd unavailable, run in a login session or use --scope system: %w", err)
			}
			if err := os.MkdirAll(dir, 0700); err != nil {
				return false, err
			}
		}
		for i, p := range paths {
			if personal {
				tmp, err := os.CreateTemp(dir, ".hoist-*")
				if err != nil {
					return false, err
				}
				defer os.Remove(tmp.Name())
				_, err = tmp.WriteString(content[i])
				closeErr := tmp.Close()
				if err != nil {
					return false, err
				}
				if closeErr != nil {
					return false, closeErr
				}
				if err = os.Rename(tmp.Name(), p); err != nil {
					return false, err
				}
			} else if err := run(content[i], "install", "-m", "0644", "/dev/stdin", p); err != nil {
				return false, err
			}
		}
	}
	if backend == "systemd" {
		if err := ctl("daemon-reload"); err != nil {
			return false, err
		}
		if action == "install" {
			if err := ctl("enable", "--now", "hoist.timer"); err != nil {
				return false, err
			}
		}
	}
	if action == "install" {
		fmt.Println("Installed", paths)
	} else {
		fmt.Println("Removed", existing)
	}
	return true, nil
}

func Run(ctx context.Context, o map[string]string) error {
	input := bufio.NewScanner(os.Stdin)
	prompted := false
	ask := func(prompt string) string {
		st, err := os.Stdin.Stat()
		if err != nil || st.Mode()&os.ModeCharDevice == 0 {
			return ""
		}
		prompted = true
		fmt.Fprint(os.Stderr, prompt+" ")
		if !input.Scan() {
			return ""
		}
		return strings.TrimSpace(input.Text())
	}
	if o["CRON"] == "" {
		action := ask("Hoist scheduling (1 install, 2 remove, 3 print, 4 status, 5 cancel)")
		switch action {
		case "1", "2", "3", "4", "5":
			action = []string{"install", "remove", "print", "status", "cancel"}[action[0]-'1']
		case "q":
			action = "cancel"
		}
		if action == "cancel" {
			return nil
		}
		o["CRON"] = action
	}
	action := o["CRON"]
	backend := o["BACKEND"]
	scope := o["SCOPE"]
	if runtime.GOOS == "darwin" {
		return errors.New("use launchd as described in docs/scheduling.md")
	}
	if backend != "" && backend != "cron" && backend != "systemd" {
		return errors.New("--backend must be cron or systemd")
	}
	if scope != "" && scope != "system" && scope != "user" {
		return errors.New("--scope must be user or system")
	}
	if action == "status" || action == "remove" {
		found := false
		for _, s := range []struct{ name, scope string }{{"cron", "system"}, {"systemd", "system"}, {"systemd", "user"}} {
			if backend != "" && backend != s.name || scope != "" && scope != s.scope {
				continue
			}
			ok, err := manage(ctx, o, s.name, s.scope == "user")
			if err != nil {
				return err
			}
			found = found || ok
		}
		if !found && action == "status" {
			return errors.New("no managed schedule installed")
		}
		return nil
	}
	if action != "print" && action != "install" {
		return errors.New("expected --cron install, print, remove or status")
	}
	if scope == "" {
		scope = "system"
		if os.Geteuid() != 0 && action == "install" {
			scope = ask("Scope (user/system)")
			if scope != "user" && scope != "system" {
				return errors.New("provide --scope user or system")
			}
		}
	}
	if scope == "user" {
		if o["USER"] != "" {
			return errors.New("--user requires --scope system")
		}
		if backend == "cron" {
			return errors.New("user schedules require systemd --user")
		}
		backend = "systemd"
	} else if o["DOCKER_HOST"] != "" {
		return errors.New("--docker-host requires --scope user")
	}
	_, sysErr := os.Stat("/run/systemd/system")
	_, cronErr := os.Stat("/etc/cron.d")
	if backend == "" {
		switch {
		case sysErr == nil && cronErr == nil && action == "install":
			backend = ask("Backend (cron/systemd)")
		case sysErr == nil:
			backend = "systemd"
		default:
			backend = "cron"
		}
	}
	if backend != "cron" && backend != "systemd" {
		return errors.New("provide --backend cron or systemd")
	}
	if action == "install" {
		if scope == "system" && (backend == "cron" && cronErr != nil || backend == "systemd" && sysErr != nil) {
			return errors.New("scheduler unavailable")
		}
		if o["SCHEDULE"] == "" {
			o["SCHEDULE"] = ask("Schedule (30min/hourly/6hourly/daily/weekly or custom)")
			if o["SCHEDULE"] == "" {
				return errors.New("provide --schedule")
			}
		}
		if scope == "system" && o["USER"] == "" {
			o["USER"] = ask("Run as user")
			if o["USER"] == "" {
				return errors.New("provide --user")
			}
		}
	}
	if prompted && action == "install" && o["DRY_RUN"] != "true" {
		prompt := fmt.Sprintf("Install %s %s schedule %q? [y/N]", scope, backend, o["SCHEDULE"])
		answer := strings.ToLower(ask(prompt))
		if answer != "y" && answer != "yes" {
			fmt.Println("Cancelled.")
			return nil
		}
	}
	_, err := manage(ctx, o, backend, scope == "user")
	return err
}
