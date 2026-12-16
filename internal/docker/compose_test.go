package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSharedPreflight(t *testing.T) {
	s := service(t)
	calls := filepath.Join(s.WorkDir, "calls")
	t.Setenv("CALLS", calls)
	c := fake(t, `
 echo "$*" >>"$CALLS"
 case "$*" in
 "compose "*"config --format json") echo '{"services":{"web":{"image":"app:latest"},"db":{"image":"db:latest","platform":"linux/arm64"}}}';;
 "compose "*"config --hash web") echo "web stable";;
 "compose version --short") echo "v2.32.0";;
 "compose "*"config --hash db") echo "db ${HASH:-stable}";;
 "compose "*"ps --all -q web") echo aaa;;
 "compose "*"ps --all -q db") echo "${ID:-bbb}";;
 "image inspect "*) echo '[{"Id":"old"}]';;
 *) exit 7;;
 esac`)
	db := s
	db.Name = "db"
	db.Image = "db:latest"
	db.Replicas = []Container{{Name: "db-1", ID: "bbb"}}
	ctx := context.Background()
	check := c.PreflightBatch()
	for _, v := range []*Service{&s, &db} {
		if err := check(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	if db.Platform != "linux/arm64" {
		t.Fatal("wrong sibling platform")
	}
	db.Labels[compose+"version"] = "2.31.0"
	t.Setenv("HASH", "drift")
	if err := check(ctx, &db); err == nil || !strings.Contains(err.Error(), "config --hash") || !strings.Contains(err.Error(), "Created with Compose 2.31.0, now using v2.32.0") || db.prepared {
		t.Fatal("reused service hash")
	}
	t.Setenv("HASH", "stable")
	t.Setenv("ID", "other")
	if err := check(ctx, &db); err == nil || db.prepared {
		t.Fatal("reused replicas")
	}
	testCalls := func(want int) {
		t.Helper()
		b, err := os.ReadFile(calls)
		if err != nil || strings.Count(string(b), "config --format json") != want {
			t.Fatalf("expected %d config resolutions, got %s, %v", want, b, err)
		}
	}
	testCalls(1)
	for _, change := range []func(*Service){
		func(v *Service) { v.Project = "two" },
		func(v *Service) { v.WorkDir = t.TempDir() },
		func(v *Service) { v.Files = []string{s.Files[1], s.Files[0]} },
		func(v *Service) {
			v.Labels = map[string]string{compose + "config-hash": "stable", compose + "project.environment_file": s.Files[0]}
		},
	} {
		v := s
		change(&v)
		if err := check(ctx, &v); err != nil {
			t.Fatal(err)
		}
	}
	testCalls(5)
	if err := c.PreflightBatch()(ctx, &s); err != nil {
		t.Fatal(err)
	}
	testCalls(6)
}

func TestPinnedServiceRechecksOriginalImage(t *testing.T) {
	s := service(t)
	s.Labels[original] = s.Image
	ctx := context.Background()
	c := fake(t, strings.Replace(fakeCompose, `echo '{"services":{"web":{"image":"app:latest","platform":"linux/amd64"}}}'`, `echo '{"services":{"web":{"image":"app:'"${TAG:-latest}"'","platform":"linux/amd64"}}}'`, 1))
	if err := c.PreflightBatch()(ctx, &s); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAG", "changed")
	if err := c.Stop(ctx, s); !errors.Is(err, ErrDrift) {
		t.Fatal(err)
	}
	if err := c.Deploy(ctx, s, Image{ID: "new"}); !errors.Is(err, ErrDrift) {
		t.Fatal(err)
	}
}
