package cli

import (
	"strings"
	"testing"
)

// TestCommandRegistration is the registration snapshot: every spec-41
// command (and subcommand) exists with a short description.
func TestCommandRegistration(t *testing.T) {
	root := newRootCmd("test")

	wantTop := []string{"init", "watch", "run", "jobs", "logs", "cancel", "retry", "config", "prompts", "doctor", "version"}
	for _, name := range wantTop {
		cmd, _, err := root.Find([]string{name})
		if err != nil || cmd == root {
			t.Errorf("command %q is not registered: %v", name, err)
			continue
		}
		if cmd.Short == "" {
			t.Errorf("command %q has no short description", name)
		}
	}

	wantSub := map[string][]string{
		"config":  {"get", "set", "show"},
		"prompts": {"list", "edit", "reset", "path"},
	}
	for parent, subs := range wantSub {
		for _, sub := range subs {
			cmd, _, err := root.Find([]string{parent, sub})
			if err != nil || !strings.HasPrefix(cmd.Use, sub) {
				t.Errorf("subcommand %q %q is not registered: %v", parent, sub, err)
				continue
			}
			if cmd.Short == "" {
				t.Errorf("subcommand %q %q has no short description", parent, sub)
			}
		}
	}

	for _, flag := range []string{"verbose", "data-dir"} {
		if root.PersistentFlags().Lookup(flag) == nil {
			t.Errorf("persistent flag --%s is not registered", flag)
		}
	}
}

func TestVersionCommand(t *testing.T) {
	out, _, err := execCLI(t, t.TempDir(), "", "version")
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	if want := "knight test\n"; out != want {
		t.Errorf("version output = %q, want %q", out, want)
	}
}
