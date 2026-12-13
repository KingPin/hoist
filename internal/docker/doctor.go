package docker

import (
	"context"
	"errors"
	"strings"
)

type Info struct {
	Version  string `json:"version,omitempty"`
	Compose  string `json:"compose,omitempty"`
	Context  string `json:"context,omitempty"`
	Platform string `json:"platform,omitempty"`
}

// Doctor probes the CLI and daemon independently to report partial results.
func (c Client) Doctor(ctx context.Context) (Info, error) {
	var info Info
	name, contextErr := c.command(ctx, "", nil, "context", "show")
	if contextErr == nil {
		info.Context = strings.TrimSpace(string(name))
	}
	compose, composeErr := c.command(ctx, "", nil, "compose", "version", "--short")
	if composeErr == nil {
		info.Compose = strings.TrimSpace(string(compose))
	}
	server, daemonErr := c.command(ctx, "", nil, "version", "--format", "{{.Server.Version}} {{.Server.Os}}/{{.Server.Arch}}")
	if daemonErr == nil {
		fields := strings.Fields(string(server))
		if len(fields) != 2 || !strings.Contains(fields[1], "/") {
			daemonErr = errors.New("unexpected Docker server version")
		} else {
			info.Version, info.Platform = fields[0], fields[1]
		}
	}
	return info, errors.Join(contextErr, composeErr, daemonErr)
}
