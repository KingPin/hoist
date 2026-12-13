package docker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

type platform struct{ OS, Architecture, Variant string }

func (p platform) canonical() platform {
	if p.Architecture == "arm64" && p.Variant == "v8" || p.Architecture == "amd64" && p.Variant == "v1" {
		p.Variant = ""
	}
	return p
}

type manifest struct {
	SchemaVersion int
	Config        struct{ Digest string }
	Manifests     []struct {
		Digest   string
		Platform platform
	}
}

func parseManifest(data []byte) (manifest, error) {
	var m manifest
	if json.Unmarshal(data, &m) != nil || m.SchemaVersion != 2 {
		return m, errors.New("invalid or unsupported registry manifest")
	}
	return m, nil
}

// Check returns the remote image config digest, the only manifest field
// comparable to a running container's image ID. No layers are pulled.
func (c Client) Check(ctx context.Context, s Service, authfile string) (string, error) {
	if !sha256Digest.MatchString(s.Current.ID) || s.Image == "" || strings.HasPrefix(s.Image, "-") || s.Invalid != "" {
		return "", errors.New("invalid local image or service identity")
	}
	var reason string
	switch {
	case authfile != "":
		reason = "service auth file"
	case c.Binary != "" && c.Binary != "docker":
		reason = "custom Docker binary"
	default:
		var id string
		id, reason = c.checkRegistry(ctx, s)
		if id != "" {
			return id, nil
		}
	}
	if c.OnCheck != nil {
		c.OnCheck(s, "Docker CLI · "+reason)
	}
	args, cleanup, err := registryArgs(authfile)
	if err != nil {
		return "", err
	}
	defer cleanup()
	return c.resolve(ctx, s, func(digest string) (manifest, error) {
		ref := s.Image
		if digest != "" {
			repo, _, _ := strings.Cut(s.Image, "@")
			ref = digestRef(repo, digest)
		}
		data, err := c.command(ctx, "", nil, append(args, "manifest", "inspect", ref)...)
		if err != nil {
			return manifest{}, err
		}
		return parseManifest(data)
	})
}

func (c Client) resolve(ctx context.Context, s Service, fetch func(digest string) (manifest, error)) (string, error) {
	m, err := fetch("")
	if err != nil {
		return "", err
	}
	if m.Manifests != nil {
		// Emulation and remote daemons make the CLI host platform unreliable.
		b, err := c.command(ctx, "", nil, "image", "inspect", s.Current.ID)
		if err != nil {
			return "", err
		}
		var local []struct {
			ID string
			platform
		}
		if json.Unmarshal(b, &local) != nil || len(local) != 1 || local[0].ID != s.Current.ID || local[0].OS == "" || local[0].Architecture == "" {
			return "", errors.New("cannot determine running image platform")
		}
		var digest string
		for _, entry := range m.Manifests {
			if entry.Platform.canonical() != local[0].canonical() {
				continue
			}
			if digest != "" || !sha256Digest.MatchString(entry.Digest) {
				return "", errors.New("ambiguous or invalid platform manifest")
			}
			digest = entry.Digest
		}
		if digest == "" {
			return "", errors.New("registry has no matching platform")
		}
		m, err = fetch(digest)
		if err != nil {
			return "", err
		}
	}
	if m.Manifests != nil || !sha256Digest.MatchString(m.Config.Digest) {
		return "", errors.New("no comparable registry image config digest")
	}
	return m.Config.Digest, nil
}
