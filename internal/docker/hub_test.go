package docker

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type hubTransport func(*http.Request) (*http.Response, error)

func (f hubTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestAnonymousCheck(t *testing.T) {
	oldID := "sha256:" + strings.Repeat("a", 64)
	newID := "sha256:" + strings.Repeat("b", 64)
	child := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":"%s"}}`, newID)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(child)))
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	for _, name := range []string{"DOCKER_CONFIG", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_AUTH_CONFIG"} {
		t.Setenv(name, "")
	}
	t.Setenv("MIRRORS", "0")
	client := fake(t, `
case "$*" in
  "info --format {{len .RegistryConfig.Mirrors}}") echo "$MIRRORS";;
  "image inspect "*) echo '[{"ID":"'"$3"'","Os":"linux","Architecture":"arm64"}]';;
  "manifest inspect "*) echo '{"schemaVersion":2,"config":{"digest":"`+oldID+`"}}';;
  *) exit 1;;
esac`)
	t.Setenv("PATH", filepath.Dir(client.Binary))
	client.Binary = "docker"
	var trace []string
	client.OnCheck = func(_ Service, name string) { trace = append(trace, name) }
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	mode := "ok"
	calls := 0
	authHost, registry, scope, imageTag := "auth.docker.io", "registry-1.docker.io", "demo/app", "latest"
	http.DefaultTransport = hubTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Scheme != "https" {
			t.Fatal("insecure request")
		}
		if _, ok := req.Context().Deadline(); !ok {
			t.Fatal("missing timeout")
		}
		var body string
		switch req.URL.Host + req.URL.Path {
		case authHost + "/token":
			if mode == "denied" {
				return &http.Response{StatusCode: 403, Body: http.NoBody}, nil
			}
			service := "registry.docker.io"
			if authHost == "ghcr.io" {
				service = "ghcr.io"
			}
			if req.URL.Query().Get("service") != service || req.URL.Query().Get("scope") != "repository:"+scope+":pull" || req.Header.Get("Authorization") != "" {
				t.Fatal("unexpected auth scope or credentials")
			}
			body = `{"token":"temporary"}`
		case registry + "/v2/" + scope + "/manifests/" + imageTag:
			if req.Header.Get("Authorization") != "Bearer temporary" {
				t.Fatal("wrong bearer token")
			}
			if mode == "redirect" {
				return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://other.invalid/"}}, Body: http.NoBody}, nil
			}
			body = fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"platform":{"os":"linux","architecture":"amd64"}},{"platform":{"os":"linux","architecture":"arm64","variant":"v8"},"digest":"%s"}]}`, digest)
		case registry + "/v2/" + scope + "/manifests/" + digest:
			body = child
			if mode == "mismatch" {
				body += " "
			}
		default:
			t.Fatalf("unexpected host or path %s", req.URL.Host+req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	check := func(ref, want, backend string) {
		t.Helper()
		trace = nil
		id, err := client.Check(context.Background(), Service{Image: ref, Current: Image{ID: oldID}}, "")
		if err != nil || id != want || strings.Join(trace, ",") != backend {
			t.Fatal(ref, id, err, trace)
		}
	}
	check("demo/app", newID, "Docker Hub HTTPS · anonymous")
	if calls != 3 {
		t.Fatalf("expected token, index and one child, got %d requests", calls)
	}
	for _, mode = range []string{"mismatch", "redirect"} {
		check("docker.io/demo/app:latest", oldID, "Docker Hub HTTPS · anonymous,Docker CLI · manifest or platform lookup failed")
	}
	authHost, registry, scope, imageTag = "ghcr.io", "ghcr.io", "org/nested/app", "v1.2.3"
	const ghcr = "ghcr.io/org/nested/app:v1.2.3"
	mode, calls = "ok", 0
	check(ghcr, newID, "GHCR HTTPS · anonymous")
	if calls != 3 {
		t.Fatalf("GHCR made %d requests", calls)
	}
	mode = "denied"
	check(ghcr, oldID, "GHCR HTTPS · anonymous,Docker CLI · token request failed")
	for _, mode = range []string{"redirect", "mismatch"} {
		check(ghcr, oldID, "GHCR HTTPS · anonymous,Docker CLI · manifest or platform lookup failed")
	}
	calls = 0
	for _, ref := range []string{
		"private:5000/app", "localhost/app", "demo/app@" + digest, "other.io/app", "nested/path/repo",
		"ghcr.io/org/app@" + digest, "ghcr.io/org/../app", "ghcr.io.evil/org/app",
		"ghcr.io:5000/org/app", "ghcr.io/app", "ghcr.io/org/app?abc",
	} {
		check(ref, oldID, "Docker CLI · unsupported image reference")
	}
	t.Setenv("MIRRORS", "1")
	check("demo/app", oldID, "Docker CLI · registry mirrors configured or unavailable")
	t.Setenv("MIRRORS", "0")
	if err := os.Mkdir(filepath.Join(dir, ".docker"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".docker", "config.json"), []byte(`{"credsStore":"secretservice"}`), 0600); err != nil {
		t.Fatal(err)
	}
	check("demo/app", oldID, "Docker CLI · Docker configuration present")
	check(ghcr, oldID, "Docker CLI · Docker configuration present")
	if calls != 0 {
		t.Fatalf("%d unexpected HTTPS requests", calls)
	}
}
