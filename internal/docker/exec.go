// Package docker runs the operator's Docker and Compose CLIs without a shell.
package docker

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"
)

type Client struct {
	Binary  string
	Timeout time.Duration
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
		return nil, fmt.Errorf("docker %s: %w", args[0], err)
	}
	return b, nil
}

func (c Client) Prune(ctx context.Context) error {
	_, err := c.command(ctx, "", nil, "image", "prune", "--force")
	return err
}
