//go:build integration

// These tests mutate only an explicitly provided isolated Docker-in-Docker service.
package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/KingPin/hoist/v2/internal/config"
	"github.com/KingPin/hoist/v2/internal/docker"
	"github.com/KingPin/hoist/v2/internal/engine"
)

func TestPinnedDeploy(t *testing.T) {
	endpoint := os.Getenv("HOIST_TEST_DOCKER_HOST")
	if endpoint == "" {
		t.Skip("set HOIST_TEST_DOCKER_HOST to a dedicated DinD endpoint")
	}
	if !regexp.MustCompile(`^tcp://(docker|127[.]0[.]0[.]1|localhost):[0-9]+$`).MatchString(endpoint) {
		t.Fatal("use a disposable Docker-in-Docker service")
	}
	t.Setenv("DOCKER_HOST", endpoint)
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	t.Setenv("DOCKER_TLS_VERIFY", "")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("hoist%d", time.Now().UnixNano())
	tag := "alpine:3.21"
	t.Setenv("HOIST_TEST_IMAGE", tag)
	client := docker.Client{}
	run := func(args ...string) string {
		out, err := docker.Run(ctx, dir, nil, append([]string{"docker"}, args...)...)
		if err != nil {
			t.Fatalf("docker %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	cleanup := func(args ...string) {
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if _, err := docker.Run(ctx, dir, nil, append([]string{"docker"}, args...)...); err != nil {
				t.Errorf("cleanup docker %v: %v", args, err)
			}
		})
	}
	run("pull", tag)
	base := run("create", tag, "true")
	cleanup("rm", base)
	original := run("commit", "--change", "LABEL org.opencontainers.image.version=1.0.0", base, name+":old")
	cleanup("image", "rm", name+":old")
	run("tag", original, tag)
	for _, project := range []string{name, name + "b"} {
		args := []string{"compose", "-p", project, "-f", filepath.Join(dir, "compose.yaml"), "-f", filepath.Join(dir, "override.yaml")}
		cleanup(append(args, "down", "--timeout", "1")...)
		run(append(args, "up", "-d", "--scale", "app=2")...)
	}
	lookup := func(project, service string) docker.Service {
		services, err := client.Discover(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range services {
			if s.Project == project && s.Name == service {
				return s
			}
		}
		t.Fatalf("missing %s/%s", project, service)
		return docker.Service{}
	}
	s := lookup(name, "app")
	neighbor := lookup(name+"b", "app").Replicas[0].ID
	db := lookup(name, "db").Replicas[0].ID
	if len(s.Replicas) != 2 || len(s.Files) != 2 {
		t.Fatal("did not preserve project identity")
	}
	if err = client.Preflight(ctx, &s); err != nil {
		t.Fatal(err)
	}
	img, err := client.Pull(ctx, s, "")
	if err != nil || img.ID == original {
		t.Fatalf("expected fresh remote image, got %+v %v", img, err)
	}
	candidate := img.ID
	run("tag", original, tag)
	if err = client.Deploy(ctx, s, img); err != nil {
		t.Fatal(err)
	}
	if err = client.WaitHealthy(ctx, s, time.Second, img); err != nil {
		t.Fatal(err)
	}
	updated := lookup(name, "app")
	if updated.Image != tag || updated.Current.ID != candidate {
		t.Fatal("lost tracked tag or deployed wrong image")
	}
	if err = client.Preflight(ctx, &updated); err != nil {
		t.Fatalf("repeat preflight: %v", err)
	}
	run("exec", updated.Replicas[1].ID, "touch", "/tmp/fail")
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		err = client.WaitHealthy(ctx, updated, time.Second, img)
		if err != nil {
			break
		}
		time.Sleep(time.Second)
	}
	if !errors.Is(err, docker.ErrUnhealthy) {
		t.Fatalf("expected unhealthy second replica, got %v", err)
	}
	run("tag", candidate, tag)
	if err = client.Deploy(ctx, s, s.Current); err != nil {
		t.Fatal(err)
	}
	if err = client.WaitHealthy(ctx, updated, time.Second, s.Current); err != nil {
		t.Fatal(err)
	}
	if lookup(name, "app").Current.ID != original || run("image", "inspect", "-f", "{{.Id}}", tag) != candidate {
		t.Fatal("rollback changed the shared tag or failed to restore old image")
	}
	// A normal run must rediscover the original tracked tag after rollback.
	restored := lookup(name, "app")
	names := []string{}
	for _, replica := range restored.Replicas {
		names = append(names, replica.Name)
	}
	opts := config.Options{"KEEP_PREVIOUS_IMAGES": "2", "IMAGE_RETENTION_DAYS": "7", "HEALTHCHECK_STABILIZE": "2s", "CACHE_LOCATION": t.TempDir(), "ONLY": strings.Join(names, ","), "PARALLEL": "2", "HEALTHCHECK_TIMEOUT": "30", "HEALTHCHECK_INTERVAL": "1"}
	for _, want := range []engine.Outcome{engine.Updated, engine.NoChange} {
		results, err := engine.Run(ctx, client, opts)
		if err != nil || len(results) != 1 || results[0].Status != want {
			t.Fatalf("engine after rollback: expected %s, got %+v, %v", want, results, err)
		}
	}
	if !strings.Contains(run("image", "ls", "--no-trunc", "--format", "{{.ID}}", "--filter", "reference=hoist-retained:*"), original) {
		t.Fatal("previous image was not retained")
	}
	opts["ROLLBACK"] = name + "/app"
	if rows, err := engine.Run(ctx, client, opts); err != nil || len(rows) != 1 || rows[0].Status != "manual_rollback" || lookup(name, "app").Current.ID != original {
		t.Fatalf("manual rollback: %v, %v", rows, err)
	}
	delete(opts, "ROLLBACK")
	if rows, err := engine.Run(ctx, client, opts); err == nil || len(rows) != 1 || rows[0].Status != "known_bad" {
		t.Fatalf("missing suppression after rollback: %v, %v", rows, err)
	}
	opts["RETRY"] = name + "/app"
	if rows, err := engine.Run(ctx, client, opts); err != nil || len(rows) != 1 || rows[0].Status != "updated" {
		t.Fatalf("manual retry: %v, %v", rows, err)
	}
	if lookup(name+"b", "app").Replicas[0].ID != neighbor || lookup(name, "db").Replicas[0].ID != db {
		t.Fatal("unrelated service recreated")
	}
}
