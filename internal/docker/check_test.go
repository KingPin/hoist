package docker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	const old = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const candidate = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const arm = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	const amd = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	t.Setenv("TRACE", filepath.Join(t.TempDir(), "calls"))
	t.Setenv("OLD", old)
	t.Setenv("CANDIDATE", candidate)
	t.Setenv("ARM", arm)
	t.Setenv("AMD", amd)
	c := fake(t, `
echo "$*" >> "$TRACE"
if [ "$1" = --config ]; then
  test -f "$2/config.json"
  grep -q private:5000 "$2/config.json"
  shift 2
elif [ "$1" = manifest ]; then
  exit 20
fi
case "$*" in
 "image inspect $OLD") echo '[{"ID":"'"$OLD"'","Os":"linux","Architecture":"'"$ARCH"'"}]';;
 "manifest inspect private:5000/app:stable") echo "$INDEX";;
 "manifest inspect private:5000/app@$ARM") echo '{"schemaVersion":2,"config":{"digest":"'"$CANDIDATE"'"}}';;
 "manifest inspect private:5000/app@$AMD") echo '{"schemaVersion":2,"config":{"digest":"'"$OLD"'"}}';;
 *) exit 21;;
esac`)
	auth := filepath.Join(t.TempDir(), "auth")
	if err := os.WriteFile(auth, []byte(`{"registry":"private:5000","username":"user","password":"secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := Service{Image: "private:5000/app:stable", Current: Image{ID: old}}
	index := fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"platform":{"os":"linux","architecture":"arm64","variant":"v8"},"digest":"%s"},{"platform":{"os":"linux","architecture":"amd64"},"digest":"%s"}]}`, arm, amd)
	t.Setenv("INDEX", index)
	for arch, want := range map[string]string{"arm64": candidate, "amd64": old, "386": ""} {
		t.Setenv("ARCH", arch)
		got, err := c.Check(context.Background(), s, auth)
		if got != want || (err != nil) != (want == "") {
			t.Fatal(arch, got, err)
		}
	}
	t.Setenv("ARCH", "amd64")
	for _, v := range []string{"broken", `{"schemaVersion":1}`, strings.Replace(index, `"arm64","variant":"v8"`, `"amd64"`, 1), `{"schemaVersion":2,"config":{"digest":"wrong"}}`} {
		t.Setenv("INDEX", v)
		if _, err := c.Check(context.Background(), s, auth); err == nil {
			t.Errorf("accepted %s", v)
		}
	}
	trace, err := os.ReadFile(os.Getenv("TRACE"))
	if err != nil || strings.Contains(string(trace), "secret") || strings.Contains(string(trace), "pull") || strings.Contains(string(trace), "login") {
		t.Fatal("unexpected call", err)
	}
}
func TestCheckSingle(t *testing.T) {
	const id = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	s := Service{Image: "app", Current: Image{ID: id}}
	c := fake(t, `test "$*" = "manifest inspect app"
 echo '{"schemaVersion":2,"config":{"digest":"`+id+`"}}'`)
	if got, err := c.Check(context.Background(), s, ""); err != nil || got != id {
		t.Fatal(got, err)
	}
}
