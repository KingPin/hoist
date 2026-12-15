package engine

// Outcome codes are part of the JSON and recorded history contracts.
type Outcome string

const (
	Ready             Outcome = "ready"
	Blocked           Outcome = "blocked"
	LocalBuild        Outcome = "local_build"
	Skipped           Outcome = "skipped"
	Paused            Outcome = "paused"
	NotComposeManaged Outcome = "not_compose_managed"
	Eligible          Outcome = "eligible"
	OutsideWindow     Outcome = "outside_window"
	NoChange          Outcome = "no_change"
	Available         Outcome = "available"
	Unknown           Outcome = "unknown"
	ConstraintBlocked Outcome = "constraint_blocked"
	MinimumAge        Outcome = "minimum_age"
	Cooldown          Outcome = "cooldown"
	KnownBad          Outcome = "known_bad"
	PeerChecked       Outcome = "peer_checked"
	UpdateLimit       Outcome = "update_limit"
	CircuitOpen       Outcome = "circuit_open"
	GroupAborted      Outcome = "group_aborted"
	Updated           Outcome = "updated"
	UpdateFailed      Outcome = "update_failed"
	Unhealthy         Outcome = "unhealthy"
	ManualRollback    Outcome = "manual_rollback"
)

func (s Outcome) blocksGroup() bool {
	switch s {
	case Blocked, LocalBuild, ConstraintBlocked, MinimumAge, Cooldown, Paused, NotComposeManaged:
		return true
	}
	return false
}

// ServiceError identifies failures that also appear in the service report.
type ServiceError struct {
	Target string
	Err    error
}

func (e ServiceError) Error() string { return e.Target + ": " + e.Err.Error() }
func (e ServiceError) Unwrap() error { return e.Err }
