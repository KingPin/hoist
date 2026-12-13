package docker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRetention(t *testing.T) {
	ctx := context.Background()
	img := Image{ID: "sha256:" + strings.Repeat("a", 64)}
	ref := "hoist-retained:123456789abc"
	path := filepath.Join(t.TempDir(), "saved")
	t.Setenv("SAVED", path)
	t.Setenv("REF", ref)
	t.Setenv("IMAGE", img.ID)
	c := fake(t, `
case "$*" in
 "image ls --no-trunc --format {{.ID}} --filter reference=$REF") if test -e "$SAVED"; then cat "$SAVED"; fi;;
 "image tag $IMAGE $REF") echo "$IMAGE" > "$SAVED";;
 "image rm --no-prune $REF") rm "$SAVED";;
 "image inspect $IMAGE") echo '[{"Id":"'"$IMAGE"'","Config":{"Labels":{"org.opencontainers.image.source":"https://example.org/project"}}}]';;
 *) exit 2;;
esac`)
	if got, err := c.Local(ctx, img.ID); err != nil || got.Source != "https://example.org/project" {
		t.Fatal(got, err)
	}
	if _, err := c.Local(ctx, "app:latest"); err == nil {
		t.Fatal("accepted a tag as a local ID")
	}
	if err := c.Keep(ctx, img, ref); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(data)) != img.ID {
		t.Fatal(err, string(data))
	}
	if err := c.Forget(ctx, img, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("did not forget")
	}
	if err := c.Forget(ctx, img, ref); err != nil {
		t.Fatal("not idempotent", err)
	}
	if err := os.WriteFile(path, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if c.Keep(ctx, img, ref) == nil || c.Forget(ctx, img, ref) == nil {
		t.Fatal("accepted conflict")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "other" {
		t.Fatal("clobbered foreign tag")
	}
	if c.Forget(ctx, img, "app:latest") == nil || c.Keep(ctx, img, "app:latest") == nil {
		t.Fatal("accepted foreign namespace")
	}
}
