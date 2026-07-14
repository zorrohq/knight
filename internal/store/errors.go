package store

import "errors"

// Sentinel errors returned by Store methods so callers can branch with
// errors.Is.
var (
	// ErrNotFound is returned when a lookup by id/key finds no row.
	ErrNotFound = errors.New("store: not found")
	// ErrInvalidTransition is returned by TransitionJob when core.CanTransition
	// rejects the requested from→to move.
	ErrInvalidTransition = errors.New("store: invalid job status transition")
	// ErrStaleState is returned by TransitionJob (and ClaimNextJob's internal
	// guard) when the optimistic WHERE status=from update affects zero rows,
	// meaning another writer changed the job's status first.
	ErrStaleState = errors.New("store: stale job state")
)
