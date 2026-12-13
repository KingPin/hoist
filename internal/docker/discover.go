package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const compose = "com.docker.compose."
const oci = "org.opencontainers.image."
const original = "io.hoist.original-image"

type Service struct {
	Name, Project, WorkDir, Image, Platform string
	Files                                   []string
	Replicas                                []Container
	Labels                                  map[string]string
	Current                                 Image
	Invalid                                 string
	prepared                                bool
}
type Container struct {
	Name, ID, Status, Health string
	StartedAt                time.Time
}
type Image struct{ ID, Version, Revision, Source string }

type inspection struct {
	ID, Name, Image string
	Config          struct {
		Image  string
		Labels map[string]string
	}
	State struct {
		Status    string
		StartedAt time.Time
		Health    struct{ Status string }
	}
}

func (c Client) inspect(ctx context.Context, ids []string) ([]inspection, error) {
	var all []inspection
	for len(ids) > 0 {
		n := min(len(ids), 128)
		b, err := c.command(ctx, "", nil, append([]string{"inspect"}, ids[:n]...)...)
		if err != nil {
			return nil, err
		}
		var batch []inspection
		if json.Unmarshal(b, &batch) != nil || len(batch) != n {
			return nil, fmt.Errorf("invalid or incomplete docker inspect")
		}
		for i, r := range batch {
			if !strings.HasPrefix(r.ID, ids[i]) || r.Name == "" || r.Image == "" || r.Config.Image == "" {
				return nil, fmt.Errorf("missing container metadata for %s", ids[i])
			}
		}
		all = append(all, batch...)
		ids = ids[n:]
	}
	return all, nil
}

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
var serviceName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func metadata(id string, labels map[string]string) Image {
	return Image{ID: id, Version: labels[oci+"version"], Revision: labels[oci+"revision"], Source: labels[oci+"source"]}
}

func serviceFor(r inspection) Service {
	l := r.Config.Labels
	s := Service{Name: l[compose+"service"], Project: l[compose+"project"], WorkDir: l[compose+"project.working_dir"], Image: r.Config.Image, Labels: l, Current: metadata(r.Image, l)}
	if v := l[compose+"project.config_files"]; v != "" {
		s.Files = strings.Split(v, ",")
	}
	if v := l[original]; v != "" {
		// A stdin override appears as a final "-" in some Compose versions.
		if n := len(s.Files); n > 0 && filepath.Base(s.Files[n-1]) == "-" {
			s.Files = s.Files[:n-1]
		}
		s.Image = v
	}
	if s.Name != "" && (!projectName.MatchString(s.Project) || !serviceName.MatchString(s.Name) || !filepath.IsAbs(s.WorkDir) || len(s.Files) == 0 || strings.EqualFold(l[compose+"oneoff"], "true")) {
		s.Invalid = "incomplete or unsafe Compose identity"
	}
	return s
}

func policy(l map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range l {
		if strings.HasPrefix(k, "com.sumguy.hoist.") || strings.HasPrefix(k, "org.hotio.pullio.") || k == compose+"config-hash" || k == compose+"project.environment_file" {
			out[k] = v
		}
	}
	return out
}

func (c Client) Discover(ctx context.Context) ([]Service, error) {
	b, err := c.command(ctx, "", nil, "ps", "--format", "{{.ID}}")
	if err != nil {
		return nil, err
	}
	rows, err := c.inspect(ctx, strings.Fields(string(b)))
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b inspection) int { return strings.Compare(a.Name, b.Name) })
	var out []Service
	seen := map[[3]string]int{}
	for _, r := range rows {
		s := serviceFor(r)
		key := [3]string{s.Project, s.WorkDir, s.Name}
		i, found := seen[key]
		if !found || s.Name == "" || s.Project == "" {
			i = len(out)
			seen[key] = i
			out = append(out, s)
		}
		dst := &out[i]
		if s.Invalid != "" || dst.Image != s.Image || dst.Current != s.Current || !slices.Equal(dst.Files, s.Files) || !maps.Equal(policy(dst.Labels), policy(s.Labels)) {
			if dst.Invalid == "" {
				dst.Invalid = "inconsistent replicas"
			}
		}
		dst.Replicas = append(dst.Replicas, Container{
			Name: strings.TrimPrefix(r.Name, "/"), ID: r.ID,
			Status: r.State.Status, Health: r.State.Health.Status, StartedAt: r.State.StartedAt,
		})
	}
	return out, nil
}
