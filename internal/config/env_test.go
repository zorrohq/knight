package config

import (
	"os"
	"strings"
	"testing"
)

func TestLoadEnv_MissingFileReturnsEmptyMap(t *testing.T) {
	p := testPaths(t)

	env, err := LoadEnv(p)
	if err != nil {
		t.Fatalf("LoadEnv: %v", err)
	}
	if len(env) != 0 {
		t.Errorf("env = %v, want empty", env)
	}
}

func TestLoadEnv_ParsesIgnoringBlankAndComments(t *testing.T) {
	p := testPaths(t)
	content := "GITHUB_TOKEN=ghp_abc123\n" +
		"\n" +
		"# a comment\n" +
		"OPENAI_API_KEY=sk-xyz\n"
	if err := os.WriteFile(p.EnvFile(), []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	env, err := LoadEnv(p)
	if err != nil {
		t.Fatalf("LoadEnv: %v", err)
	}
	if env["GITHUB_TOKEN"] != "ghp_abc123" {
		t.Errorf("GITHUB_TOKEN = %q, want ghp_abc123", env["GITHUB_TOKEN"])
	}
	if env["OPENAI_API_KEY"] != "sk-xyz" {
		t.Errorf("OPENAI_API_KEY = %q, want sk-xyz", env["OPENAI_API_KEY"])
	}
	if len(env) != 2 {
		t.Errorf("env = %v, want exactly 2 keys", env)
	}
}

func TestLoadEnv_ValueContainingEqualsSplitsOnFirst(t *testing.T) {
	p := testPaths(t)
	content := "SOME_URL=https://example.com/?a=1&b=2\n"
	if err := os.WriteFile(p.EnvFile(), []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	env, err := LoadEnv(p)
	if err != nil {
		t.Fatalf("LoadEnv: %v", err)
	}
	want := "https://example.com/?a=1&b=2"
	if env["SOME_URL"] != want {
		t.Errorf("SOME_URL = %q, want %q", env["SOME_URL"], want)
	}
}

func TestSaveEnv_MergePreservesUnrelatedKeysAndComments(t *testing.T) {
	p := testPaths(t)
	original := "# top comment\n" +
		"GITHUB_TOKEN=old-token\n" +
		"\n" +
		"# another comment\n" +
		"OPENAI_API_KEY=sk-keep\n"
	if err := os.WriteFile(p.EnvFile(), []byte(original), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if err := SaveEnv(p, "GITHUB_TOKEN", "new-token"); err != nil {
		t.Fatalf("SaveEnv: %v", err)
	}

	raw, err := os.ReadFile(p.EnvFile())
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	got := string(raw)

	for _, want := range []string{"# top comment", "# another comment", "OPENAI_API_KEY=sk-keep", "GITHUB_TOKEN=new-token"} {
		if !strings.Contains(got, want) {
			t.Errorf("saved .env missing %q; got:\n%s", want, got)
		}
	}
	if strings.Contains(got, "old-token") {
		t.Errorf("saved .env still contains old value; got:\n%s", got)
	}

	env, err := LoadEnv(p)
	if err != nil {
		t.Fatalf("LoadEnv: %v", err)
	}
	if env["GITHUB_TOKEN"] != "new-token" {
		t.Errorf("GITHUB_TOKEN = %q, want new-token", env["GITHUB_TOKEN"])
	}
	if env["OPENAI_API_KEY"] != "sk-keep" {
		t.Errorf("OPENAI_API_KEY = %q, want sk-keep (preserved)", env["OPENAI_API_KEY"])
	}
}

func TestSaveEnv_AppendsNewKeyToMissingFile(t *testing.T) {
	p := testPaths(t)

	if err := SaveEnv(p, "ANTHROPIC_API_KEY", "sk-ant-123"); err != nil {
		t.Fatalf("SaveEnv: %v", err)
	}

	env, err := LoadEnv(p)
	if err != nil {
		t.Fatalf("LoadEnv: %v", err)
	}
	if env["ANTHROPIC_API_KEY"] != "sk-ant-123" {
		t.Errorf("ANTHROPIC_API_KEY = %q, want sk-ant-123", env["ANTHROPIC_API_KEY"])
	}
}

func TestSaveEnv_Enforces0600(t *testing.T) {
	p := testPaths(t)

	if err := SaveEnv(p, "GITHUB_TOKEN", "tok"); err != nil {
		t.Fatalf("SaveEnv: %v", err)
	}

	info, err := os.Stat(p.EnvFile())
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf(".env mode = %o, want 0600", perm)
	}
}

func TestSaveEnv_ValueContainingEqualsRoundTrips(t *testing.T) {
	p := testPaths(t)
	value := "part1=part2=part3"

	if err := SaveEnv(p, "WEIRD_VALUE", value); err != nil {
		t.Fatalf("SaveEnv: %v", err)
	}

	env, err := LoadEnv(p)
	if err != nil {
		t.Fatalf("LoadEnv: %v", err)
	}
	if env["WEIRD_VALUE"] != value {
		t.Errorf("WEIRD_VALUE = %q, want %q", env["WEIRD_VALUE"], value)
	}
}

func TestEnv_GitHubToken(t *testing.T) {
	env := Env{"GITHUB_TOKEN": "abc"}
	if env.GitHubToken() != "abc" {
		t.Errorf("GitHubToken() = %q, want abc", env.GitHubToken())
	}
	if (Env{}).GitHubToken() != "" {
		t.Errorf("GitHubToken() on empty env should be empty")
	}
}

func TestEnv_ProviderKey(t *testing.T) {
	env := Env{
		"OPENAI_API_KEY":    "openai-key",
		"ANTHROPIC_API_KEY": "anthropic-key",
		"GOOGLE_API_KEY":    "google-key",
	}

	cases := []struct {
		provider string
		want     string
	}{
		{"openai", "openai-key"},
		{"anthropic", "anthropic-key"},
		{"google-genai", "google-key"},
	}
	for _, tc := range cases {
		got, err := env.ProviderKey(tc.provider)
		if err != nil {
			t.Errorf("ProviderKey(%q): %v", tc.provider, err)
		}
		if got != tc.want {
			t.Errorf("ProviderKey(%q) = %q, want %q", tc.provider, got, tc.want)
		}
	}

	if _, err := env.ProviderKey("unknown-provider"); err == nil {
		t.Error("ProviderKey(unknown-provider): want error, got nil")
	}
}

func TestCheckPermissions_WarnsOnBadModes(t *testing.T) {
	p := testPaths(t)
	if err := os.WriteFile(p.EnvFile(), []byte("GITHUB_TOKEN=x\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Chmod(p.DataDir, 0o755); err != nil {
		t.Fatalf("chmod: %v", err)
	}

	warnings := CheckPermissions(p)
	if len(warnings) != 2 {
		t.Fatalf("warnings = %v, want 2", warnings)
	}
}

func TestCheckPermissions_NoWarningsWhenCorrect(t *testing.T) {
	p := testPaths(t)
	if err := p.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	if err := SaveEnv(p, "GITHUB_TOKEN", "x"); err != nil {
		t.Fatalf("SaveEnv: %v", err)
	}

	warnings := CheckPermissions(p)
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}
}
