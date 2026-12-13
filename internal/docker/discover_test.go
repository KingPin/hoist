package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fake(t *testing.T, body string) Client {
	t.Helper()
	p := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nset -eu\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	return Client{Binary: p, Timeout: 2 * time.Second}
}

func TestDiscover(t *testing.T) {
	c := fake(t, `
case "$1" in
ps) printf 'aaa\nbbb\nccc\nddd\n';;
inspect)
[ "$#" = 5 ]
echo '[
{"Id":"aaa","Name":"/web-4","Image":"old","Config":{"Image":"web","Labels":{"com.docker.compose.service":"web","com.docker.compose.project":"x","com.docker.compose.project.working_dir":"/work","com.docker.compose.project.config_files":"/first,/second","com.sumguy.hoist.update":"true"}}},
{"Id":"bbb","Name":"/web-2","Image":"old","Config":{"Image":"web","Labels":{"com.docker.compose.service":"web","com.docker.compose.project":"x","com.docker.compose.project.working_dir":"/work","com.docker.compose.project.config_files":"/first,/second","com.sumguy.hoist.update":"false"}}},
{"Id":"ccc","Name":"/web-3","Image":"old","Config":{"Image":"web","Labels":{"com.docker.compose.service":"web","com.docker.compose.project":"y","com.docker.compose.project.working_dir":"/work","com.docker.compose.project.config_files":"/first,/second"}}},
{"Id":"ddd","Name":"/standalone","Image":"old","Config":{"Image":"app"}}]';;
*) exit 1;;
esac`)
	got, err := c.Discover(context.Background())
	if err != nil || len(got) != 3 || got[1].Invalid == "" || len(got[1].Replicas) != 2 || got[1].Replicas[0].Name != "web-2" || got[2].Project != "y" || got[2].Files[1] != "/second" || got[0].Replicas[0].Name != "standalone" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestMissingReplica(t *testing.T) {
	for _, output := range []string{"[]", "broken"} {
		c := fake(t, "if [ \"$1\" = ps ]; then echo aaa; else echo "+output+"; fi")
		if _, err := c.Discover(context.Background()); err == nil {
			t.Fatal("accepted incomplete inspect")
		}
	}
}

func TestCommandDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Run(ctx, "", nil, "sh", "-c", "sleep 5 & wait")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("late cancellation: %v", err)
	}
}

func TestReplicaState(t *testing.T) {
	c := fake(t, `
case "$1" in
ps) echo aaa;;
inspect) echo '[{"Id":"aaa","Name":"/app","Image":"old","Config":{"Image":"app"},"State":{"Status":"running","StartedAt":"2026-12-13T12:34:56.123Z","Health":{"Status":"healthy"}}}]';;
*) exit 1;;
esac`)
	services, err := c.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r := services[0].Replicas[0]
	if r.Status != "running" || r.Health != "healthy" || r.StartedAt.Format(time.RFC3339Nano) != "2026-12-13T12:34:56.123Z" {
		t.Fatal(r)
	}
}
