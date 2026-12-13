package docker

import (
	"context"
	"strings"
	"testing"
)

func TestDoctor(t *testing.T) {
	c := fake(t, `
case "$*" in
 "context show") echo remote;;
 "version --format "*) echo "29.1 linux/arm64";;
 "compose version --short") echo "2.4";;
 *) exit 42;;
esac`)
	info, err := c.Doctor(context.Background())
	if err != nil || info.Platform != "linux/arm64" || info.Context != "remote" || info.Version != "29.1" || info.Compose != "2.4" {
		t.Fatal(info, err)
	}
}
func TestSafeDiagnostics(t *testing.T) {
	c := fake(t, "echo 'unauthorized: leaked@example.com' >&2; exit 7")
	_, err := c.command(context.Background(), "", nil, "--config", "/secret", "manifest", "inspect", "repo:secret")
	if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "leaked") || !strings.Contains(err.Error(), "manifest inspect") || !strings.Contains(err.Error(), "credentials") {
		t.Fatal(err)
	}
}
