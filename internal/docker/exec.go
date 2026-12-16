// Package docker runs the operator's Docker and Compose CLIs without a shell.
package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

type Client struct {
	Binary         string
	MinFreeSpaceMB int
	Timeout        time.Duration
	OnCheck        func(Service, string) // Optional concurrent registry backend trace.
}

// Run executes hooks with their own process group. The caller owns the deadline.
func Run(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	return execute(ctx, dir, env, nil, args...)
}

func execute(ctx context.Context, dir string, env []string, in io.Reader, args ...string) ([]byte, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("missing executable")
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), env...)
	cmd.Stdin = in
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	b, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return b, err
}

func (c Client) command(ctx context.Context, dir string, in io.Reader, args ...string) ([]byte, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	bin := c.Binary
	if bin == "" {
		bin = "docker"
	}
	b, err := execute(ctx, dir, nil, in, append([]string{bin}, args...)...)
	if err != nil {
		if args[0] == "--config" && len(args) > 2 {
			args = args[2:]
		}
		action := args[0]
		switch action {
		case "manifest", "image", "context":
			if len(args) > 1 {
				action += " " + args[1]
			}
		case "compose":
			for i := 1; i < len(args); i++ {
				if strings.HasPrefix(args[i], "-") {
					i++
					continue
				}
				action += " " + args[i]
				break
			}
		}
		return nil, fmt.Errorf("docker %s%s: %w", action, hint(err), err)
	}
	return b, nil
}

func (c Client) Prune(ctx context.Context) error {
	_, err := c.command(ctx, "", nil, "image", "prune", "--force")
	return err
}

// Docker stderr can contain credentials or values from Compose interpolation.
func hint(err error) string {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return ""
	}
	msg := strings.ToLower(string(exit.Stderr))
	switch {
	case strings.Contains(msg, "unauthorized"), strings.Contains(msg, "authentication required"), strings.Contains(msg, "pull access denied"):
		return " (check registry credentials and repository access)"
	case strings.Contains(msg, "permission denied"):
		return " (check daemon and file permissions)"
	case strings.Contains(msg, "cannot connect"), strings.Contains(msg, "connection refused"):
		return " (check Docker context and daemon availability)"
	case strings.Contains(msg, "manifest unknown"), strings.Contains(msg, "no such manifest"):
		return " (registry manifest unavailable)"
	case strings.Contains(msg, "toomanyrequests"), strings.Contains(msg, "too many requests"):
		return " (registry rate limit reached)"
	case strings.Contains(msg, "no such image"):
		return " (local image missing)"
	}
	return ""
}
