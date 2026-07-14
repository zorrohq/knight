package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRunDoctorChecks(t *testing.T) {
	ok := func(detail string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return detail, nil }
	}
	fail := func(msg string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return "", errors.New(msg) }
	}

	tests := []struct {
		name       string
		checks     []doctorCheck
		wantFailed bool
		wantOut    []string
	}{
		{
			name: "all pass",
			checks: []doctorCheck{
				{Name: "alpha", Required: true, Run: ok("fine")},
				{Name: "beta", Required: false, Run: ok("")},
			},
			wantFailed: false,
			wantOut:    []string{"✓ alpha — fine", "✓ beta"},
		},
		{
			name: "required failure",
			checks: []doctorCheck{
				{Name: "alpha", Required: true, Run: fail("token missing — run 'knight init'")},
				{Name: "beta", Required: true, Run: ok("fine")},
			},
			wantFailed: true,
			wantOut:    []string{"✗ alpha — token missing — run 'knight init'", "✓ beta — fine"},
		},
		{
			name: "optional failure does not fail doctor",
			checks: []doctorCheck{
				{Name: "alpha", Required: true, Run: ok("fine")},
				{Name: "repo", Required: false, Run: fail("not a git repository")},
			},
			wantFailed: false,
			wantOut:    []string{"✗ repo (optional) — not a git repository"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			failed := runDoctorChecks(context.Background(), &out, tt.checks)
			if failed != tt.wantFailed {
				t.Errorf("runDoctorChecks failed = %v, want %v", failed, tt.wantFailed)
			}
			for _, want := range tt.wantOut {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output missing %q:\n%s", want, out.String())
				}
			}
		})
	}
}

// TestDoctorCommandExitsOne runs the real doctor command against an empty
// data dir with a fake unavailable harness: required checks fail, the
// command must return exit code 1 via exitError (never panic).
func TestDoctorCommandExitsOne(t *testing.T) {
	withFakeHarness(t, errors.New("not installed"))

	out, _, err := execCLI(t, t.TempDir(), "", "doctor")
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != 1 {
		t.Fatalf("doctor on empty setup: err = %v, want exit code 1", err)
	}
	if !strings.Contains(out, "✗") || !strings.Contains(out, "GITHUB_TOKEN") {
		t.Errorf("doctor output should show failing checks with remediation:\n%s", out)
	}
}

// TestDoctorBuildsConfiguredHarnessChecks verifies both harnesses appear and
// the configured one is marked.
func TestDoctorBuildsConfiguredHarnessChecks(t *testing.T) {
	withFakeHarness(t, nil)
	a := &app{dataDir: t.TempDir()}

	names := make(map[string]bool)
	for _, c := range buildDoctorChecks(a) {
		names[c.Name] = c.Required
	}
	if req, ok := names["harness claude (configured)"]; !ok || !req {
		t.Errorf("expected a required 'harness claude (configured)' check, got %v", names)
	}
	if req, ok := names["harness pi"]; !ok || req {
		t.Errorf("expected an optional 'harness pi' check, got %v", names)
	}
}
