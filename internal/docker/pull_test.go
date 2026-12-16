package docker

import (
	"context"
	"strings"
	"testing"
)

func TestRejectDeviceCredentials(t *testing.T) {
	if err := authConfig(t.TempDir(), "/dev/null"); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("expected refusal before reading device: %v", err)
	}
}

func TestPullUsesRegistryDigest(t *testing.T) {
	const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	c := fake(t, `
case "$*" in
 "pull "*) printf '%s\n' "$OUTPUT";;
 "image inspect registry:5000/repo@`+digest+`") echo '[{"Id":"candidate"}]';;
 "image inspect "*) echo '[{"Id":"retagged"}]';;
 *) exit 1;;
esac`)
	s := service(t)
	s.prepared = true
	s.Image = "registry:5000/repo:stable"
	t.Setenv("OUTPUT", "layer: already exists\nDigest: "+digest+"\nStatus: up to date")
	got, err := c.Pull(context.Background(), s, "")
	if err != nil || got.ID != "candidate" {
		t.Fatalf("inspected mutable tag: %+v %v", got, err)
	}
	s.Image = "registry:5000/repo"
	got, err = c.Pull(context.Background(), s, "")
	if err != nil || got.ID != "candidate" {
		t.Fatalf("lost registry port: %+v %v", got, err)
	}
	for _, output := range []string{"", "Digest: invalid", "Digest: " + digest + "\nDigest: " + digest} {
		t.Setenv("OUTPUT", output)
		if _, err := c.Pull(context.Background(), s, ""); err == nil {
			t.Errorf("accepted ambiguous pull %q", output)
		}
	}
	s.Image += "@" + digest
	t.Setenv("OUTPUT", "Digest: sha256:"+strings.Repeat("b", 64))
	if _, err := c.Pull(context.Background(), s, ""); err == nil {
		t.Fatal("accepted changed pin")
	}
}

func TestDiskGuard(t *testing.T) {
	c := fake(t, `
case "$*" in
 "context inspect "*) echo "$ENDPOINT";;
 "info "*) echo "$ROOT";;
 "pull "*) echo 'Digest: sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';;
 "image inspect "*) echo '[{"Id":"new"}]';;
 *) exit 1;;
esac`)
	s := service(t)
	s.prepared = true
	t.Setenv("ROOT", s.WorkDir)
	t.Setenv("ENDPOINT", "ssh://remote")
	c.MinFreeSpaceMB = 1
	if _, err := c.Pull(context.Background(), s, ""); err == nil || !strings.Contains(err.Error(), "local Docker socket") {
		t.Fatal(err)
	}
	t.Setenv("ENDPOINT", "unix:///var/run/docker.sock")
	c.MinFreeSpaceMB = 2147483647
	if _, err := c.Pull(context.Background(), s, ""); err == nil || !strings.Contains(err.Error(), "free space") {
		t.Fatal(err)
	}
	c.MinFreeSpaceMB = 1
	if _, err := c.Pull(context.Background(), s, ""); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROOT", s.WorkDir+"/missing")
	if _, err := c.Pull(context.Background(), s, ""); err == nil {
		t.Fatal("unchecked filesystem")
	}
}
