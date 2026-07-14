package core

import "testing"

// TestCanTransition_ValidTransitions walks every entry in ValidTransitions
// and asserts that each listed target is legal, and that every other known
// JobStatus is rejected. This makes ValidTransitions itself the source of
// truth: if it changes, this test's expectations change with it.
func TestCanTransition_ValidTransitions(t *testing.T) {
	allStatuses := []JobStatus{
		StatusPending,
		StatusRunning,
		StatusCompleted,
		StatusFailed,
		StatusCancelled,
	}

	for from, allowed := range ValidTransitions {
		allowedSet := make(map[JobStatus]bool, len(allowed))
		for _, to := range allowed {
			allowedSet[to] = true
		}

		for _, to := range allStatuses {
			want := allowedSet[to]
			if got := CanTransition(from, to); got != want {
				t.Errorf("CanTransition(%q, %q) = %v, want %v", from, to, got, want)
			}
		}
	}
}

// TestCanTransition_Legal spells out each individually legal transition from
// the spec so a regression in ValidTransitions itself is caught explicitly.
func TestCanTransition_Legal(t *testing.T) {
	cases := []struct {
		from, to JobStatus
	}{
		{StatusPending, StatusRunning},
		{StatusPending, StatusCancelled},
		{StatusRunning, StatusCompleted},
		{StatusRunning, StatusFailed},
		{StatusRunning, StatusCancelled},
		{StatusFailed, StatusPending},
	}
	for _, c := range cases {
		if !CanTransition(c.from, c.to) {
			t.Errorf("CanTransition(%q, %q) = false, want true", c.from, c.to)
		}
	}
}

// TestCanTransition_Illegal covers transitions that must be rejected,
// including reversals, skips, and self-transitions.
func TestCanTransition_Illegal(t *testing.T) {
	cases := []struct {
		from, to JobStatus
	}{
		{StatusPending, StatusPending},
		{StatusPending, StatusCompleted},
		{StatusPending, StatusFailed},
		{StatusRunning, StatusPending},
		{StatusRunning, StatusRunning},
		{StatusFailed, StatusRunning},
		{StatusFailed, StatusCompleted},
		{StatusFailed, StatusCancelled},
		{StatusFailed, StatusFailed},
		{StatusCancelled, StatusPending},
		{StatusCompleted, StatusPending},
	}
	for _, c := range cases {
		if CanTransition(c.from, c.to) {
			t.Errorf("CanTransition(%q, %q) = true, want false", c.from, c.to)
		}
	}
}

// TestCanTransition_TerminalStates asserts that Completed and Cancelled have
// no outgoing transitions at all — they are true terminal states.
func TestCanTransition_TerminalStates(t *testing.T) {
	terminal := []JobStatus{StatusCompleted, StatusCancelled}
	allStatuses := []JobStatus{
		StatusPending,
		StatusRunning,
		StatusCompleted,
		StatusFailed,
		StatusCancelled,
	}

	for _, from := range terminal {
		if len(ValidTransitions[from]) != 0 {
			t.Errorf("ValidTransitions[%q] = %v, want empty (terminal state)", from, ValidTransitions[from])
		}
		for _, to := range allStatuses {
			if CanTransition(from, to) {
				t.Errorf("CanTransition(%q, %q) = true, want false (terminal state)", from, to)
			}
		}
	}
}

// TestCanTransition_UnknownStatus asserts that unknown/empty statuses on
// either side never yield a legal transition.
func TestCanTransition_UnknownStatus(t *testing.T) {
	unknown := JobStatus("bogus")

	cases := []struct {
		from, to JobStatus
	}{
		{unknown, StatusPending},
		{unknown, StatusRunning},
		{StatusPending, unknown},
		{StatusRunning, unknown},
		{unknown, unknown},
		{"", StatusPending},
		{StatusPending, ""},
		{"", ""},
	}
	for _, c := range cases {
		if CanTransition(c.from, c.to) {
			t.Errorf("CanTransition(%q, %q) = true, want false", c.from, c.to)
		}
	}
}
