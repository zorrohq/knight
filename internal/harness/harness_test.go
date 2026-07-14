package harness

import (
	"reflect"
	"strings"
	"testing"
)

func TestRegistryNew(t *testing.T) {
	pi, err := New("pi", nil)
	if err != nil || pi.Name() != "pi" {
		t.Fatalf("New(pi) = %v, %v", pi, err)
	}
	cl, err := New("claude", nil)
	if err != nil || cl.Name() != "claude" {
		t.Fatalf("New(claude) = %v, %v", cl, err)
	}
	_, err = New("bogus", nil)
	if err == nil {
		t.Fatal("New(bogus) should error")
	}
	// The error must list the valid names.
	if !strings.Contains(err.Error(), "claude") || !strings.Contains(err.Error(), "pi") {
		t.Errorf("error should list valid names: %v", err)
	}
}

func TestRegistryNames(t *testing.T) {
	if got := Names(); !reflect.DeepEqual(got, []string{"claude", "pi"}) {
		t.Fatalf("Names() = %v", got)
	}
}

func TestAvailableHints(t *testing.T) {
	// Point PATH at an empty dir so LookPath fails for both binaries.
	t.Setenv("PATH", t.TempDir())

	pi := newPi(nil)
	if err := pi.Available(); err == nil {
		t.Error("pi.Available should fail with empty PATH")
	} else if !strings.Contains(err.Error(), "npm install -g @mariozechner/pi-coding-agent") {
		t.Errorf("pi hint missing: %v", err)
	}

	cl := newClaude(nil)
	if err := cl.Available(); err == nil {
		t.Error("claude.Available should fail with empty PATH")
	} else if !strings.Contains(err.Error(), "claude.com/claude-code") {
		t.Errorf("claude hint missing: %v", err)
	}
}
