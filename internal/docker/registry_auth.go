package docker

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Only Docker's exact registry keys can supply credentials. In particular,
// never match a hostname substring, path-scoped credential or alternate port.
func registryKey(key, registry string) bool {
	key = strings.TrimSuffix(strings.TrimPrefix(key, "https://"), "/")
	if registry != "registry-1.docker.io" {
		return key == registry
	}
	switch key {
	case "index.docker.io/v1", "index.docker.io", "docker.io", "registry-1.docker.io":
		return true
	}
	return false
}

// A nonstandard key for the target host may have Docker-specific scope.
func registryHost(key, registry string) bool {
	key = strings.ToLower(key)
	if _, rest, ok := strings.Cut(key, "://"); ok {
		key = rest
	}
	host, _, _ := strings.Cut(key, "/")
	return registryKey(strings.TrimSuffix(strings.TrimSuffix(host, ":443"), "."), registry)
}

// Reasons are shown in verbose output. Never expose config values or parse errors.
func registryAuth(registry string) (authorization, reason string) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", "Docker home unavailable"
	}
	path := filepath.Join(home, ".docker", "config.json")
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", ""
	}
	const limit = 1 << 20
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return "", "unsupported Docker configuration"
	}
	f, err := os.Open(path)
	if err != nil {
		return "", "Docker configuration unreadable"
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	var cfg struct {
		CurrentContext, CredsStore string
		CredHelpers                map[string]string
		Auths                      map[string]json.RawMessage
		HTTPHeaders                map[string]string
	}
	if err != nil || len(data) > limit || json.Unmarshal(data, &cfg) != nil || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return "", "invalid Docker configuration"
	}
	if cfg.CurrentContext != "" && cfg.CurrentContext != "default" || len(cfg.HTTPHeaders) > 0 {
		return "", "custom Docker configuration"
	}
	if cfg.CredsStore != "" {
		return "", "Docker credential store"
	}
	for key := range cfg.CredHelpers {
		if registryHost(key, registry) {
			return "", "registry credential helper"
		}
	}
	for key, raw := range cfg.Auths {
		if !registryKey(key, registry) {
			if registryHost(key, registry) {
				return "", "unsupported registry credential key"
			}
			continue
		}
		if registry != "registry-1.docker.io" && registry != "ghcr.io" {
			return "", "custom registry credentials"
		}
		if authorization != "" {
			return "", "ambiguous registry credentials"
		}
		var entry struct{ Auth, IdentityToken, RegistryToken string }
		if json.Unmarshal(raw, &entry) != nil || entry.IdentityToken != "" || entry.RegistryToken != "" || entry.Auth == "" {
			return "", "unsupported registry credentials"
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(entry.Auth)
		user, password, ok := bytes.Cut(decoded, []byte(":"))
		if err != nil || !ok || len(user) == 0 || len(password) == 0 || bytes.ContainsAny(decoded, "\r\n\x00") || strings.ContainsAny(entry.Auth, "\r\n") {
			return "", "invalid registry credentials"
		}
		authorization = "Basic " + entry.Auth
	}
	return authorization, ""
}
