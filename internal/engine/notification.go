package engine

import (
	"context"
	"errors"
	"strings"

	"github.com/KingPin/hoist/v2/internal/docker"
)

// External messages must not include interpolated Compose values, local paths,
// hook commands, registry credentials or raw Docker errors.
func (r Result) notificationReason() string {
	switch r.Status {
	case KnownBad:
		return "Previously unhealthy image suppressed"
	case ConstraintBlocked:
		return "Image version outside the configured constraint"
	case GroupAborted:
		return "Another member of the update group could not proceed"
	case Unhealthy:
		return "Replica exited or failed its health check"
	case UpdateFailed, Blocked:
	default:
		return ""
	}
	switch {
	case errors.Is(r.Err, context.DeadlineExceeded):
		return "Operation timed out"
	case errors.Is(r.Err, context.Canceled):
		return "Operation canceled"
	case errors.Is(r.Err, docker.ErrDiskSpace):
		return docker.ErrDiskSpace.Error()
	case errors.Is(r.Err, docker.ErrDrift):
		return "Project changed during the update"
	case r.VerifiedHealth == "failed":
		return "Could not verify replica health"
	}
	if r.Err != nil {
		msg := r.Err.Error()
		switch {
		case strings.HasPrefix(msg, "Compose image mismatch"):
			return "Compose image differs from the tracked image"
		case strings.HasPrefix(msg, "Compose configuration hash mismatch"):
			return "Compose configuration changed"
		case strings.HasPrefix(msg, "service absent from resolved Compose"):
			return "Service missing from Compose configuration"
		case strings.HasPrefix(msg, "partial replica selection"):
			return "Select all replicas together"
		case strings.HasPrefix(msg, "service is already unhealthy"):
			return "Service already unhealthy"
		case strings.HasPrefix(msg, "update hook"):
			return "Update hook failed validation or execution"
		case strings.HasPrefix(msg, "docker pull"):
			return "Image pull failed"
		case strings.HasPrefix(msg, "docker compose up"):
			return "Compose recreation failed"
		}
	}
	if r.Status == Blocked {
		return "Preflight blocked the update. Run hoist --doctor"
	}
	return "Update failed. Check hoist --history"
}
