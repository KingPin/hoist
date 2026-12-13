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

func TestRegistryCheck(t *testing.T) {
	oldID := "sha256:" + strings.Repeat("a", 64)
	newID := "sha256:" + strings.Repeat("b", 64)
	child := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":"%s"}}`, newID)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(child)))
	index := fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"platform":{"os":"linux","architecture":"amd64"}},{"platform":{"os":"linux","architecture":"arm64","variant":"v8"},"digest":"%s"}]}`, digest)
	pin := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(index)))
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
	wantBasic := ""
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
			if req.Header.Get("Authorization") != wantBasic {
				t.Fatal("wrong token request credential")
			}
			if mode == "redirect-auth" {
				return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://other.invalid/token"}}, Body: http.NoBody}, nil
			}
			if mode == "denied" {
				return &http.Response{StatusCode: 403, Body: http.NoBody}, nil
			}
			if mode == "limited-token" {
				return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
			}
			service := "registry.docker.io"
			if authHost == "ghcr.io" {
				service = "ghcr.io"
			}
			if req.URL.Query().Get("service") != service || req.URL.Query().Get("scope") != "repository:"+scope+":pull" {
				t.Fatal("unexpected auth scope or credentials")
			}
			body = `{"token":"temporary"}`
			if mode == "access" {
				body = `{"access_token":"temporary"}`
			}
		case registry + "/v2/" + scope + "/manifests/" + imageTag:
			if req.Header.Get("Authorization") != "Bearer temporary" {
				t.Fatal("wrong bearer token")
			}
			if mode == "redirect" {
				return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://other.invalid/"}}, Body: http.NoBody}, nil
			}
			if mode == "limited-index" {
				return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
			}
			body = index
			if mode == "bad-index" {
				body += " "
			}
		case registry + "/v2/" + scope + "/manifests/" + digest:
			if req.Header.Get("Authorization") != "Bearer temporary" {
				t.Fatal("credential isolation on child manifest")
			}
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
	check("demo/app@"+digest, newID, "Docker Hub HTTPS · anonymous · digest pin")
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
	imageTag, mode = pin, "ok"
	check(ghcr+"@"+pin, newID, "GHCR HTTPS · anonymous · digest pin")
	mode = "bad-index"
	check("ghcr.io/org/nested/app@"+pin, oldID, "GHCR HTTPS · anonymous · digest pin,Docker CLI · manifest or platform lookup failed")
	imageTag = "v1.2.3"
	calls = 0
	for _, ref := range []string{"private:5000/app", "localhost/app", "other.io/app", "ghcr.io.evil/org/app", "ghcr.io:5000/org/app"} {
		check(ref, oldID, "Docker CLI · unsupported registry")
	}
	check("ghcr.io/org/app@sha256:abc", oldID, "Docker CLI · unsupported image digest")
	for _, ref := range []string{
		"nested/path/repo", "ghcr.io/org/../app", "ghcr.io/app", "ghcr.io/org/app?abc",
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
	check("demo/app", oldID, "Docker CLI · Docker credential store")
	check(ghcr, oldID, "Docker CLI · Docker credential store")
	if calls != 0 {
		t.Fatalf("%d unexpected HTTPS requests", calls)
	}

	setConfig := func(cfg string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".docker", "config.json"), []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
	}
	setConfig(`{"auths":{"https://index.docker.io/v1/":{"auth":"dTpo"},"ghcr.io":{"auth":"dTpn"},"other.invalid":{"auth":"unsupported"}}}`)
	mode, wantBasic = "access", "Basic dTpn"
	check(ghcr, newID, "GHCR HTTPS · authenticated")
	mode = "redirect-auth"
	check(ghcr, oldID, "GHCR HTTPS · authenticated,Docker CLI · token request failed")
	mode = "denied"
	check(ghcr, oldID, "GHCR HTTPS · authenticated,Docker CLI · token request failed")
	authHost, registry, scope, imageTag = "auth.docker.io", "registry-1.docker.io", "demo/app", "latest"
	mode, wantBasic = "ok", "Basic dTpo"
	check("demo/app", newID, "Docker Hub HTTPS · authenticated")
	// A Docker Hub login must not be used to obtain this registry's token.
	const stirling = "docker.stirlingpdf.com/stirlingtools/stirling-pdf:latest-fat"
	registry, scope, imageTag, wantBasic = "docker.stirlingpdf.com", "stirlingtools/stirling-pdf", "latest-fat", ""
	check(stirling, newID, "Stirling PDF HTTPS · anonymous")
	for _, mode = range []string{"limited-token", "limited-index"} {
		check(stirling, oldID, "Stirling PDF HTTPS · anonymous,Docker CLI · registry rate limit reached")
	}
	mode = "redirect"
	check(stirling, oldID, "Stirling PDF HTTPS · anonymous,Docker CLI · manifest or platform lookup failed")
	mode, calls = "ok", 0
	check("docker.stirlingpdf.com/private/app", oldID, "Docker CLI · unsupported image reference")
	check("docker.stirlingpdf.com.evil/stirlingtools/app", oldID, "Docker CLI · unsupported registry")
	setConfig(`{"auths":{"docker.stirlingpdf.com":{"auth":"dTpo"}}}`)
	check(stirling, oldID, "Docker CLI · custom registry credentials")
	setConfig(`{"auths":{"https://Docker.StirlingPDF.com:443/v1/":{"auth":"dTpo"}}}`)
	check(stirling, oldID, "Docker CLI · unsupported registry credential key")
	setConfig(`{"credHelpers":{"docker.stirlingpdf.com":"helper"}}`)
	check(stirling, oldID, "Docker CLI · registry credential helper")
	if calls != 0 {
		t.Fatal("unexpected direct requests for unsupported origins, namespaces or credentials")
	}
	registry, scope, imageTag = "registry-1.docker.io", "demo/app", "latest"
	setConfig(`{"auths":{"ghcr.io":{"auth":"dTpn"},"docker.io.example":{"auth":"dTpo"}},"credHelpers":{"private.invalid":"helper"}}`)
	wantBasic = ""
	check("demo/app", newID, "Docker Hub HTTPS · anonymous")
	calls = 0
	for _, tc := range []struct{ cfg, reason string }{
		{`{"auths":{"docker.io":{"auth":"broken"}}}`, "invalid registry credentials"},
		{`{"auths":{"docker.io/demo":{"auth":"dTpo"}}}`, "unsupported registry credential key"},
		{`{"auths":{"http://index.docker.io/v1/":{"auth":"dTpo"}}}`, "unsupported registry credential key"},
		{`{"auths":{"docker.io":{"auth":"dTpo","identitytoken":"unused"}}}`, "unsupported registry credentials"},
		{`{"auths":{"docker.io":{"auth":"dTpo"},"index.docker.io":{"auth":"dTpn"}}}`, "ambiguous registry credentials"},
		{`{"currentContext":"remote"}`, "custom Docker configuration"},
		{`{"HttpHeaders":{"X-Token":"unused"}}`, "custom Docker configuration"},
		{`{"credHelpers":{"https://index.docker.io/v1/":"private"}}`, "registry credential helper"},
		{`malformed`, "invalid Docker configuration"},
	} {
		setConfig(tc.cfg)
		check("demo/app", oldID, "Docker CLI · "+tc.reason)
	}
	t.Setenv("DOCKER_HOST", "unix:///private")
	check("demo/app", oldID, "Docker CLI · DOCKER_HOST configured")
	if calls != 0 {
		t.Fatal("unexpected requests for unsupported settings")
	}
}
