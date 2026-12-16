package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var ErrLocalBuild = errors.New("locally built image without an explicit registry reference")
var ErrDrift = errors.New("project changed or cannot be verified")
var ErrRestartFailed = errors.New("could not restart previously stopped replicas")
var ErrUnhealthy = errors.New("replica exited or unhealthy")

func (c Client) compose(ctx context.Context, s Service, img string, cmd ...string) ([]byte, error) {
	args := []string{"compose", "--project-directory", s.WorkDir, "-p", s.Project}
	if files := s.Labels[compose+"project.environment_file"]; files != "" {
		for _, path := range strings.Split(files, ",") {
			args = append(args, "--env-file", path)
		}
	}
	for _, file := range s.Files {
		args = append(args, "-f", file)
	}
	var stdin io.Reader
	if img != "" {
		// Compose persists the overridden image in Config.Image. Keep the tracked
		// tag separately so the next invocation can reconstruct the original input.
		override, err := json.Marshal(map[string]any{"services": map[string]any{s.Name: map[string]any{"image": img, "labels": map[string]string{original: s.Image}}}})
		if err != nil {
			return nil, err
		}
		stdin = bytes.NewReader(override)
		args = append(args, "-f", "-")
	}
	return c.command(ctx, s.WorkDir, stdin, append(args, cmd...)...)
}

// Do not echo malformed config, credentials or arbitrary label values in history.
var printableImage = regexp.MustCompile(`^([a-z0-9.-]+(:[0-9]+)?/)?[a-z0-9._/-]+(:[a-zA-Z0-9._-]+)?(@sha256:[0-9a-f]{64})?$`)
var composeVersion = regexp.MustCompile(`^v?[0-9]+[.][0-9]+[.][0-9]+$`)
var configHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func imageDescription(ref string) string {
	if len(ref) > 512 || !printableImage.MatchString(ref) {
		return "[redacted]"
	}
	return ref
}

func (c Client) checkConfig(ctx context.Context, s Service) error {
	img := ""
	if s.Labels[original] != "" {
		img = s.Current.ID
	}
	b, err := c.compose(ctx, s, img, "config", "--hash", s.Name)
	if err != nil {
		return err
	}
	parts := strings.Fields(string(b))
	if len(parts) != 2 || parts[0] != s.Name {
		return errors.New("Compose did not return the expected service configuration hash")
	}
	running := s.Labels[compose+"config-hash"]
	if running == "" {
		return errors.New("running container has no Compose configuration hash")
	}
	if parts[1] != running {
		msg := "Compose configuration hash mismatch"
		if configHash.MatchString(parts[1]) && configHash.MatchString(running) {
			msg += fmt.Sprintf(" (running %.12s, resolved %.12s)", running, parts[1])
		}
		if previous := s.Labels[compose+"version"]; composeVersion.MatchString(previous) {
			if output, err := c.command(ctx, "", nil, "compose", "version", "--short"); err == nil {
				current := strings.TrimSpace(string(output))
				if composeVersion.MatchString(current) && strings.TrimPrefix(current, "v") != strings.TrimPrefix(previous, "v") {
					msg += fmt.Sprintf(". Created with Compose %s, now using %s", previous, current)
				}
			}
		}
		return errors.New(msg + ". Compare docker compose config --hash using the original files, environment and Compose version. Restore those inputs or redeploy the intended configuration")
	}
	return nil
}

type resolvedProject struct {
	Services map[string]struct {
		Image, Platform string
		Build           *struct{}
	}
}

type composeCache map[[4]string]resolvedProject

// PreflightBatch shares only the image and build metadata for one serial
// project batch. Service hashes, local images and replica IDs stay uncached.
func (c Client) PreflightBatch() func(context.Context, *Service) error {
	cache := make(composeCache)
	return func(ctx context.Context, s *Service) error { return c.preflight(ctx, s, cache) }
}

func (c Client) Preflight(ctx context.Context, s *Service) error { return c.preflight(ctx, s, nil) }

func (c Client) preflight(ctx context.Context, s *Service, cache composeCache) error {
	s.prepared = false
	if s.Invalid != "" || !serviceName.MatchString(s.Name) || !projectName.MatchString(s.Project) || !filepath.IsAbs(s.WorkDir) || len(s.Files) == 0 || len(s.Replicas) == 0 || s.Current.ID == "" || s.Image == "" || strings.HasPrefix(s.Image, "-") {
		return errors.New("invalid Compose service")
	}
	files := s.Files
	if env := s.Labels[compose+"project.environment_file"]; env != "" {
		files = append(files, strings.Split(env, ",")...)
	}
	for _, path := range files {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("expected absolute path: %s", path)
		}
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("missing Compose input: %s", path)
		}
	}
	if err := c.matchImage(ctx, s, cache); err != nil {
		return err
	}
	if err := c.checkConfig(ctx, *s); err != nil {
		return err
	}
	old, err := c.inspectImage(ctx, s.Current.ID, "")
	if err != nil {
		return err
	}
	if old.ID != s.Current.ID {
		return errors.New("previous image unavailable")
	}
	if err := c.verifyIDs(ctx, *s); err != nil {
		return err
	}
	s.prepared = true
	return nil
}

func (c Client) matchImage(ctx context.Context, s *Service, cache composeCache) error {
	key := [4]string{s.Project, s.WorkDir, strings.Join(s.Files, "\x00"), s.Labels[compose+"project.environment_file"]}
	config, found := cache[key]
	if !found {
		b, err := c.compose(ctx, *s, "", "config", "--format", "json")
		if err != nil {
			return err
		}
		if json.Unmarshal(b, &config) != nil {
			return errors.New("invalid Compose configuration response")
		}
		if cache != nil {
			cache[key] = config
		}
	}
	svc, ok := config.Services[s.Name]
	if !ok {
		return errors.New("service absent from resolved Compose configuration. Run docker compose config --services with the original files and profiles, then restore the missing service or profile")
	}
	if svc.Image == "" {
		if svc.Build != nil {
			return ErrLocalBuild
		}
		return errors.New("resolved Compose service has no image or build")
	}
	if svc.Image != s.Image {
		return fmt.Errorf("Compose image mismatch (tracked %s, resolved %s). Run docker compose config --images with the original files and environment. Restore the tracked image or redeploy the intended reference", imageDescription(s.Image), imageDescription(svc.Image))
	}
	s.Platform = svc.Platform
	return nil
}

func (c Client) revalidate(ctx context.Context, s Service) error {
	// A pinned override masks changes to the underlying image in config --hash.
	if s.Labels[original] != "" {
		if err := c.matchImage(ctx, &s, nil); err != nil {
			return err
		}
	}
	return c.checkConfig(ctx, s)
}

func (c Client) verifyIDs(ctx context.Context, s Service) error {
	ids, err := c.ids(ctx, s)
	if err != nil {
		return err
	}
	expected := map[string]bool{}
	for _, r := range s.Replicas {
		expected[r.ID] = true
	}
	for _, id := range ids {
		if !expected[id] {
			return errors.New("replicas changed since discovery")
		}
		delete(expected, id)
	}
	return nil
}

func (s Service) PullKey() string {
	if !s.prepared {
		return ""
	}
	return s.Image + "\x00" + s.Platform
}

func (c Client) ids(ctx context.Context, s Service) ([]string, error) {
	b, err := c.compose(ctx, s, "", "ps", "--all", "-q", s.Name)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(b))
	if len(ids) != len(s.Replicas) {
		return nil, fmt.Errorf("expected %d replicas, found %d", len(s.Replicas), len(ids))
	}
	return ids, nil
}

func (c Client) replicas(ctx context.Context, s Service) ([]inspection, error) {
	ids, err := c.ids(ctx, s)
	if err != nil {
		return nil, err
	}
	rows, err := c.inspect(ctx, ids)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[r.ID] || r.Config.Labels[compose+"project"] != s.Project || r.Config.Labels[compose+"service"] != s.Name {
			return nil, errors.New("unexpected Compose replica")
		}
		seen[r.ID] = true
	}
	return rows, nil
}

func (c Client) Deploy(ctx context.Context, s Service, img Image) error {
	if !s.prepared || img.ID == "" {
		return errors.New("deployment requires service preflight and image ID")
	}
	if err := c.revalidate(ctx, s); err != nil {
		return errors.Join(ErrDrift, err)
	}
	// A rollback may need to replace partially recreated containers.
	if img.ID != s.Current.ID {
		if err := c.verifyIDs(ctx, s); err != nil {
			return errors.Join(ErrDrift, err)
		}
	}
	if _, err := c.compose(ctx, s, img.ID, "up", "-d", "--no-deps", "--pull", "never", "--no-build", "--scale", fmt.Sprintf("%s=%d", s.Name, len(s.Replicas)), s.Name); err != nil {
		return err
	}
	rows, err := c.replicas(ctx, s)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Image != img.ID {
			return fmt.Errorf("%s: unexpected image ID after recreation", r.Name)
		}
		if r.State.Status != "running" {
			return fmt.Errorf("%s: %w", r.Name, ErrUnhealthy)
		}
	}
	return nil
}

func (c Client) WaitHealthy(ctx context.Context, s Service, interval time.Duration, expected Image) error {
	return c.Stable(ctx, s, interval, expected, 0)
}

func (c Client) Stable(ctx context.Context, s Service, interval time.Duration, expected Image, window time.Duration) error {
	var since time.Time
	var previous map[string]time.Time
	if interval <= 0 {
		interval = 2 * time.Second
	}
	for {
		rows, err := c.replicas(ctx, s)
		if err != nil {
			return err
		}
		ready := true
		current := make(map[string]time.Time, len(rows))
		for _, r := range rows {
			current[r.ID] = r.State.StartedAt
			if r.Image != expected.ID {
				return fmt.Errorf("%s: %w: unexpected image during health check", r.Name, ErrDrift)
			}
			if r.State.Status == "dead" || r.State.Status == "exited" || r.State.Health.Status == "unhealthy" {
				return fmt.Errorf("%s: %w", r.Name, ErrUnhealthy)
			}
			if r.State.Status != "running" || r.State.Health.Status != "" && r.State.Health.Status != "healthy" {
				ready = false
			}
		}
		delay := interval
		if ready {
			if since.IsZero() || !maps.Equal(previous, current) {
				since = time.Now()
			}
			remaining := window - time.Since(since)
			if remaining <= 0 {
				return nil
			}
			delay = min(delay, remaining)
		} else {
			since = time.Time{}
		}
		previous = current
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func (c Client) Stop(ctx context.Context, s Service) error {
	if !s.prepared {
		return errors.New("stop requires preflight")
	}
	if err := c.revalidate(ctx, s); err != nil {
		return errors.Join(ErrDrift, err)
	}
	if err := c.verifyIDs(ctx, s); err != nil {
		return errors.Join(ErrDrift, err)
	}
	for i, r := range s.Replicas {
		if _, err := c.command(ctx, "", nil, "stop", r.ID); err != nil {
			s.Replicas = s.Replicas[:i]
			if restartErr := c.Start(context.WithoutCancel(ctx), s); restartErr != nil {
				return errors.Join(err, ErrRestartFailed, restartErr)
			}
			return err
		}
	}
	return nil
}

func (c Client) Start(ctx context.Context, s Service) error {
	var errs []error
	for _, r := range s.Replicas {
		if _, err := c.command(ctx, "", nil, "start", r.ID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
