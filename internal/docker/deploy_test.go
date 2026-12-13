package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fakeCompose = `
case "$*" in
 "compose "*config*"--hash web") echo "web ${HASH:-stable}";;
 "compose "*"config --format json") echo '{"services":{"web":{"image":"app:latest","platform":"linux/amd64"}}}';;
 "compose "*"ps --all -q web") echo aaa;;
 "image inspect "*) echo '[{"Id":"'${IMG:-old}'","Config":{"Labels":{"org.opencontainers.image.version":"1.2.0"}}}]';;
 "inspect aaa") echo '[{"Id":"aaa","Name":"/web-1","Image":"'${ACTUAL:-old}'","Config":{"Image":"app:latest","Labels":{"com.docker.compose.project":"one","com.docker.compose.service":"web"}},"State":{"Status":"running","Health":{"Status":"'${HEALTH:-healthy}'"}}}]';;
 "pull --platform linux/amd64 app:latest") echo Digest: sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa;;
 "compose "*"up "*)
 [ "$*" = "compose --project-directory $PWD -p one -f $PWD/base.yml -f $PWD/other.yml -f - up -d --no-deps --pull never --no-build --scale web=1 web" ]
 cat > "$PWD/override";;
 *) exit 7;;
esac
`

func service(t *testing.T) Service {
	dir := t.TempDir()
	files := []string{filepath.Join(dir, "base.yml"), filepath.Join(dir, "other.yml")}
	for _, p := range files {
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return Service{Name: "web", Project: "one", WorkDir: dir, Files: files, Image: "app:latest", Current: Image{ID: "old"}, Labels: map[string]string{compose + "config-hash": "stable"}, Replicas: []Container{{Name: "web-1", ID: "aaa"}}}
}

func TestDeploy(t *testing.T) {
	ctx := context.Background()
	c := fake(t, fakeCompose)
	s := service(t)
	if err := c.Preflight(ctx, &s); err != nil {
		t.Fatal(err)
	}
	if s.PullKey() == "" {
		t.Fatal("cannot share pull")
	}
	t.Setenv("IMG", "new")
	img, err := c.Pull(ctx, s, "")
	if err != nil || img.Version != "1.2.0" {
		t.Fatalf("%v %v", img, err)
	}
	if err = c.Deploy(ctx, s, img); err == nil {
		t.Fatal("accepted wrong image after deployment")
	}
	t.Setenv("ACTUAL", "new")
	if err = c.Deploy(ctx, s, img); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(s.WorkDir, "override"))
	if err != nil || !strings.Contains(string(data), `"image":"new"`) {
		t.Fatal(string(data), err)
	}
	t.Setenv("HEALTH", "unhealthy")
	if err = c.WaitHealthy(ctx, s, time.Millisecond, img); !errors.Is(err, ErrUnhealthy) {
		t.Fatal(err)
	}
}

func TestPreflightRefusal(t *testing.T) {
	s := service(t)
	c := fake(t, fakeCompose)
	t.Setenv("HASH", "other")
	if err := c.Preflight(context.Background(), &s); err == nil {
		t.Fatal("accepted changed config")
	}
	t.Setenv("HASH", "stable")
	s.Replicas = append(s.Replicas, Container{ID: "bbb"})
	if err := c.Preflight(context.Background(), &s); err == nil {
		t.Fatal("accepted changed replicas")
	}
}

func TestStopFailureRestoresPrefix(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calls")
	t.Setenv("CALLS", path)
	c := fake(t, `case "$*" in
 "compose "*"config --hash web") echo "web stable";;
 "compose "*"ps --all -q web") echo "aaa bbb ccc";;
 *) echo "$*" >>"$CALLS"; [ "$*" != "stop bbb" ] && [ "$*" != "${FAIL_START:-}" ];;
 esac`)
	s := service(t)
	s.prepared = true
	s.Replicas = append(s.Replicas, Container{ID: "bbb"}, Container{ID: "ccc"})
	if err := c.Stop(context.Background(), s); err == nil {
		t.Fatal("missing stop failure")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "stop aaa\nstop bbb\nstart aaa\n" {
		t.Fatal(string(got), err)
	}
	t.Setenv("FAIL_START", "start aaa")
	if err := c.Stop(context.Background(), s); !errors.Is(err, ErrRestartFailed) || !strings.Contains(err.Error(), "docker stop") || !strings.Contains(err.Error(), "docker start") {
		t.Fatal("missing failed restart or original stop error", err)
	}
}

func TestIsolatedCredentials(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	original := `{"currentContext":"remote","auths":{"other":{"auth":"not-shared"}}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "credential")
	if err := os.WriteFile(path, []byte(`{"registry":"example.org","username":"foo","password":"bar"}`), 0600); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := authConfig(dst, path); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dst, "config.json"))
	if err != nil || string(b) != `{"currentContext":"remote","auths":{"example.org":{"auth":"Zm9vOmJhcg=="}}}` {
		t.Fatal("invalid temporary credential configuration")
	}
}

func TestPlatformInspect(t *testing.T) {
	c := fake(t, `
case "$*" in
"pull --platform linux/arm64 app:latest") echo Digest: sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa;;
"image inspect --platform linux/arm64 app@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa") echo '[{"Id":"arm-image"}]';;
*) exit 1;;
esac`)
	s := service(t)
	s.Platform = "linux/arm64"
	s.prepared = true
	got, err := c.Pull(context.Background(), s, "")
	if err != nil || got.ID != "arm-image" {
		t.Fatalf("wrong platform: %+v %v", got, err)
	}
}

func TestRejectReplacedReplica(t *testing.T) {
	s := service(t)
	c := fake(t, strings.Replace(fakeCompose, "echo aaa;;", "echo ${REPLICA:-aaa};;", 1))
	ctx := context.Background()
	if err := c.Preflight(ctx, &s); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REPLICA", "bbb")
	if err := c.Stop(ctx, s); !errors.Is(err, ErrDrift) {
		t.Fatalf("expected stop refusal before command, got %v", err)
	}
	if err := c.Deploy(ctx, s, Image{ID: "new"}); err == nil {
		t.Fatal("accepted concurrent change")
	}
	if _, err := os.Stat(filepath.Join(s.WorkDir, "override")); !os.IsNotExist(err) {
		t.Fatal("ran up after changed replica")
	}
}

func TestWaitRefusesChangedImage(t *testing.T) {
	s := service(t)
	c := fake(t, fakeCompose)
	if err := c.WaitHealthy(context.Background(), s, time.Millisecond, Image{ID: "new"}); !errors.Is(err, ErrDrift) {
		t.Fatalf("expected image drift, got %v", err)
	}
}

func TestStable(t *testing.T) {
	c := fake(t, fakeCompose)
	ctx := context.Background()
	s := service(t)
	start := time.Now()
	if err := c.Stable(ctx, s, time.Millisecond, s.Current, 25*time.Millisecond); err != nil || time.Since(start) < 25*time.Millisecond {
		t.Fatal("early or failed stabilization", err)
	}
	t.Setenv("HEALTH", "unhealthy")
	if err := c.Stable(ctx, s, time.Millisecond, s.Current, time.Second); !errors.Is(err, ErrUnhealthy) {
		t.Fatal(err)
	}
	t.Setenv("HEALTH", "starting")
	limited, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancel()
	if err := c.Stable(limited, s, time.Millisecond, s.Current, 10*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestStableRestartsWindowAfterReplicaRestart(t *testing.T) {
	s := service(t)
	polls := filepath.Join(s.WorkDir, "polls")
	t.Setenv("POLLS", polls)
	c := fake(t, `
case "$*" in
 "compose "*"ps --all -q web") echo aaa;;
 "inspect aaa")
    started=00
    if test -f "$POLLS"; then started=01; fi
    echo poll >> "$POLLS"
    echo '[{"Id":"aaa","Name":"/web-1","Image":"old","Config":{"Image":"app:latest","Labels":{"com.docker.compose.project":"one","com.docker.compose.service":"web"}},"State":{"Status":"running","StartedAt":"2026-01-02T03:04:'"$started"'Z","Health":{"Status":"healthy"}}}]';;
 *) exit 7;;
esac`)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Stable(ctx, s, time.Second, s.Current, 5*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(polls)
	if err != nil || strings.Count(string(data), "poll") < 3 {
		t.Fatal("restart did not reset stabilization", string(data), err)
	}
}

func TestPreflightBuildAndDriftDetails(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ svc, want string }{
		{`{"build":{"context":"sensitive"}}`, "locally built image"},
		{`{"image":"app:latest","build":{"context":"sensitive"}}`, ""},
		{`{"image":"app:stable"}`, "tracked app:latest, resolved app:stable"},
		{`{"image":"https://user:sensitive@example.org/app"}`, "resolved [redacted]"},
		{`{}`, "no image or build"},
	} {
		s := service(t)
		c := fake(t, strings.Replace(fakeCompose, `{"image":"app:latest","platform":"linux/amd64"}`, tc.svc, 1))
		err := c.Preflight(ctx, &s)
		if tc.want == "" {
			if err != nil || !s.prepared {
				t.Fatal(err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "sensitive") || s.prepared {
			t.Fatal(tc.svc, err)
		}
		if errors.Is(err, ErrLocalBuild) != (tc.want == "locally built image") {
			t.Fatal(err)
		}
	}
	s := service(t)
	s.Labels[compose+"config-hash"] = strings.Repeat("a", 64)
	t.Setenv("HASH", strings.Repeat("b", 64))
	c := fake(t, fakeCompose)
	if err := c.Preflight(ctx, &s); err == nil || !strings.Contains(err.Error(), "running aaaaaaaaaaaa, resolved bbbbbbbbbbbb") {
		t.Fatal(err)
	}
}
