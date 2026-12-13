package docker

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Leave pins, unknown registries and ports to Docker.
var hubTag = regexp.MustCompile(`^([a-z0-9][a-z0-9_-]*/)?[a-z0-9][a-z0-9_.-]*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?$`)

var ghcrTag = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*(/[a-z0-9][a-z0-9_.-]*)+(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?$`)

// Docker CLI can resolve every child of a multi-platform index. Fetch only the
// running platform on supported registries. Any miss falls back to Docker.
func (c Client) checkRegistry(ctx context.Context, s Service) (id, reason string) {
	// Registry and token origins are fixed. Never follow a server-supplied realm.
	label, tokenURL, registry := "Docker Hub HTTPS", "https://auth.docker.io/token?service=registry.docker.io", "https://registry-1.docker.io"
	ref, ghcr := strings.CutPrefix(s.Image, "ghcr.io/")
	if ghcr {
		if !ghcrTag.MatchString(ref) {
			return "", "unsupported image reference"
		}
		label, tokenURL, registry = "GHCR HTTPS", "https://ghcr.io/token?service=ghcr.io", "https://ghcr.io"
	} else {
		ref = strings.TrimPrefix(ref, "docker.io/")
		if !hubTag.MatchString(ref) || strings.HasPrefix(ref, "localhost/") || sha256Digest.MatchString(ref) {
			return "", "unsupported image reference"
		}
	}
	for _, name := range []string{"DOCKER_CONFIG", "DOCKER_AUTH_CONFIG", "DOCKER_HOST", "DOCKER_CONTEXT"} {
		if os.Getenv(name) != "" {
			return "", name + " configured"
		}
	}
	basic, reason := registryAuth(ghcr)
	if reason != "" {
		return "", reason
	}
	timeout := 5 * time.Second
	if c.Timeout > 0 {
		timeout = min(timeout, c.Timeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	mirrors, err := c.command(ctx, "", nil, "info", "--format", "{{len .RegistryConfig.Mirrors}}")
	if err != nil || strings.TrimSpace(string(mirrors)) != "0" {
		return "", "registry mirrors configured or unavailable"
	}

	repo, tag, ok := strings.Cut(ref, ":")
	if !ok {
		tag = "latest"
	}
	if !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	if c.OnCheck != nil {
		method := "anonymous"
		if basic != "" {
			method = "authenticated"
		}
		c.OnCheck(s, label+" · "+method)
	}
	scope := url.QueryEscape("repository:" + repo + ":pull")
	body, err := registryGet(ctx, tokenURL+"&scope="+scope, basic)
	var auth struct {
		Token       string
		AccessToken string `json:"access_token"`
	}
	if err != nil || json.Unmarshal(body, &auth) != nil {
		return "", "token request failed"
	}
	if auth.Token == "" {
		auth.Token = auth.AccessToken
	}
	if auth.Token == "" {
		return "", "token request failed"
	}
	id, err = c.resolve(ctx, s, func(digest string) (manifest, error) {
		key := tag
		if digest != "" {
			key = digest
		}
		b, err := registryGet(ctx, registry+"/v2/"+repo+"/manifests/"+key, "Bearer "+auth.Token)
		if err != nil {
			return manifest{}, err
		}
		if digest != "" && fmt.Sprintf("sha256:%x", sha256.Sum256(b)) != digest {
			return manifest{}, errors.New("platform manifest digest mismatch")
		}
		return parseManifest(b)
	})
	if err != nil {
		return "", "manifest or platform lookup failed"
	}
	return id, ""
}

func registryGet(ctx context.Context, endpoint, authorization string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	if strings.HasPrefix(authorization, "Bearer ") {
		req.Header.Set("Accept", "application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json")
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("registry lookup unavailable")
	}
	const limit = 2 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(b) > limit {
		return nil, errors.New("invalid registry response")
	}
	return b, nil
}
