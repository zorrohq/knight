package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Env holds secrets loaded from .env: GITHUB_TOKEN plus provider API keys.
// Never logged directly — see Redact for config, and keep secrets out of
// slog calls entirely.
type Env map[string]string

// LoadEnv reads .env, ignoring blank lines and #-comments, and preserving
// values verbatim (no trimming, no quote stripping). A missing file returns
// an empty, non-nil Env rather than an error.
func LoadEnv(p Paths) (Env, error) {
	env := Env{}

	data, err := os.ReadFile(p.EnvFile())
	if errors.Is(err, os.ErrNotExist) {
		return env, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading env file %s: %w — check filesystem permissions", p.EnvFile(), err)
	}

	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		idx := strings.Index(line, "=") // split on first "=" only
		if idx < 0 {
			continue // malformed line, ignore
		}
		key := strings.TrimSpace(line[:idx])
		if key == "" {
			continue
		}
		env[key] = line[idx+1:]
	}

	return env, nil
}

// SaveEnv merges key=value into .env: it reads the existing file, replaces
// the line for key if present (in place) or appends a new line if not, and
// writes the result back atomically at 0600. Every other line — including
// comments and unrelated keys — is preserved verbatim; keys are never
// dropped.
func SaveEnv(p Paths, key, value string) error {
	path := p.EnvFile()

	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading env file %s: %w — check filesystem permissions", path, err)
	}

	var lines []string
	if len(data) > 0 {
		content := strings.TrimSuffix(string(data), "\n")
		lines = strings.Split(content, "\n")
	}

	newLine := key + "=" + value
	found := false
	for i, line := range lines {
		raw := strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		idx := strings.Index(raw, "=")
		if idx < 0 {
			continue
		}
		if strings.TrimSpace(raw[:idx]) == key {
			lines[i] = newLine
			found = true
			break
		}
	}
	if !found {
		lines = append(lines, newLine)
	}

	out := strings.Join(lines, "\n") + "\n"
	if err := atomicWrite(path, []byte(out), 0o600); err != nil {
		return fmt.Errorf("saving env file %s: %w", path, err)
	}
	return nil
}

// GitHubToken returns GITHUB_TOKEN, or "" if unset.
func (e Env) GitHubToken() string { return e["GITHUB_TOKEN"] }

// ProviderKey returns the API key env var for provider. This is the single
// source of the provider→env-var mapping (v1 duplicated it — CLI-AR-02):
// openai→OPENAI_API_KEY, anthropic→ANTHROPIC_API_KEY,
// google-genai→GOOGLE_API_KEY.
func (e Env) ProviderKey(provider string) (string, error) {
	switch provider {
	case "openai":
		return e["OPENAI_API_KEY"], nil
	case "anthropic":
		return e["ANTHROPIC_API_KEY"], nil
	case "google-genai":
		return e["GOOGLE_API_KEY"], nil
	default:
		return "", fmt.Errorf("unknown provider %q — valid providers: openai, anthropic, google-genai", provider)
	}
}

// CheckPermissions returns human-readable warnings (with a chmod
// remediation hint) if .env isn't 0600 or the data dir isn't 0700. Files
// that don't exist yet are skipped rather than warned about.
func CheckPermissions(p Paths) []string {
	var warnings []string

	if info, err := os.Stat(p.EnvFile()); err == nil {
		if mode := info.Mode().Perm(); mode != 0o600 {
			warnings = append(warnings, fmt.Sprintf(
				"%s has permissions %04o, expected 0600 — run 'chmod 600 %s' to fix",
				p.EnvFile(), mode, p.EnvFile(),
			))
		}
	}

	if info, err := os.Stat(p.DataDir); err == nil {
		if mode := info.Mode().Perm(); mode != 0o700 {
			warnings = append(warnings, fmt.Sprintf(
				"%s has permissions %04o, expected 0700 — run 'chmod 700 %s' to fix",
				p.DataDir, mode, p.DataDir,
			))
		}
	}

	return warnings
}
