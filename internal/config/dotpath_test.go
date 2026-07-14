package config

import (
	"reflect"
	"testing"
)

func TestGetSet_AllScalarFields(t *testing.T) {
	cfg := defaultConfig()

	cases := []struct {
		key   string
		value string
	}{
		{"trigger_keyword", "@bot"},
		{"poll_interval_seconds", "45"},
		{"concurrency", "3"},
		{"harness", "pi"},
		{"model", "gpt-5"},
		{"provider", "anthropic"},
		{"model_low", "claude-haiku"},
		{"temperature", "0.7"},
		{"max_steps", "50"},
		{"command_timeout_seconds", "600"},
		{"job_timeout_minutes", "200"},
		{"max_attempts", "3"},
		{"plan_mode", "true"},
		{"base_branch", "develop"},
		{"git_user_name", "Sir Knight"},
		{"git_user_email", "knight@example.com"},
		{"bot_name", "knight[bot2]"},
		{"bot_email", "bot@example.com"},
	}

	for _, tc := range cases {
		if err := Set(cfg, tc.key, tc.value); err != nil {
			t.Fatalf("Set(%q, %q): %v", tc.key, tc.value, err)
		}
		got, err := Get(cfg, tc.key)
		if err != nil {
			t.Fatalf("Get(%q): %v", tc.key, err)
		}
		if got != tc.value {
			t.Errorf("Get(%q) = %q, want %q", tc.key, got, tc.value)
		}
	}
}

func TestGetSet_HarnessExtraArgs_CommaSeparated(t *testing.T) {
	cfg := defaultConfig()

	if err := Set(cfg, "harness_extra_args", "--verbose, --foo=bar ,--baz"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	want := []string{"--verbose", "--foo=bar", "--baz"}
	if !reflect.DeepEqual(cfg.HarnessExtraArgs, want) {
		t.Errorf("HarnessExtraArgs = %v, want %v", cfg.HarnessExtraArgs, want)
	}

	got, err := Get(cfg, "harness_extra_args")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != "--verbose,--foo=bar,--baz" {
		t.Errorf("Get(harness_extra_args) = %q, want %q", got, "--verbose,--foo=bar,--baz")
	}

	if err := Set(cfg, "harness_extra_args", ""); err != nil {
		t.Fatalf("Set(empty): %v", err)
	}
	if cfg.HarnessExtraArgs != nil {
		t.Errorf("HarnessExtraArgs after empty Set = %v, want nil", cfg.HarnessExtraArgs)
	}
}

func TestGetSet_BadKeyErrors(t *testing.T) {
	cfg := defaultConfig()

	if _, err := Get(cfg, "does_not_exist"); err == nil {
		t.Error("Get(does_not_exist): want error, got nil")
	}
	if err := Set(cfg, "does_not_exist", "x"); err == nil {
		t.Error("Set(does_not_exist): want error, got nil")
	}
}

func TestSet_TypeCoercionErrors(t *testing.T) {
	cfg := defaultConfig()

	if err := Set(cfg, "poll_interval_seconds", "not-an-int"); err == nil {
		t.Error("Set(poll_interval_seconds, not-an-int): want error, got nil")
	}
	if err := Set(cfg, "temperature", "not-a-float"); err == nil {
		t.Error("Set(temperature, not-a-float): want error, got nil")
	}
	if err := Set(cfg, "plan_mode", "not-a-bool"); err == nil {
		t.Error("Set(plan_mode, not-a-bool): want error, got nil")
	}
}

func TestSet_InvalidEnumRejected(t *testing.T) {
	cfg := defaultConfig()

	if err := Set(cfg, "provider", "not-a-provider"); err == nil {
		t.Error("Set(provider, not-a-provider): want error, got nil")
	}
	// Valid enum values (including empty) should be accepted.
	for _, v := range []string{"", "openai", "anthropic", "google-genai"} {
		if err := Set(cfg, "provider", v); err != nil {
			t.Errorf("Set(provider, %q): %v", v, err)
		}
	}

	if err := Set(cfg, "harness", "not-a-harness"); err == nil {
		t.Error("Set(harness, not-a-harness): want error, got nil")
	}
	if err := Set(cfg, "harness", ""); err == nil {
		t.Error("Set(harness, \"\"): want error, got nil (harness has no empty enum value)")
	}
	for _, v := range []string{"claude", "pi"} {
		if err := Set(cfg, "harness", v); err != nil {
			t.Errorf("Set(harness, %q): %v", v, err)
		}
	}
}
