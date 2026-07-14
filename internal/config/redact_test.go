package config

import "testing"

func TestRedact_MasksSensitiveFieldNames(t *testing.T) {
	cfg := defaultConfig()
	cfg.Model = "gpt-5"
	cfg.Provider = "openai"

	m := Redact(cfg)
	if m["model"] != "gpt-5" {
		t.Errorf("model = %v, want gpt-5 (non-sensitive field untouched)", m["model"])
	}
	if m["provider"] != "openai" {
		t.Errorf("provider = %v, want openai (non-sensitive field untouched)", m["provider"])
	}
}

// TestRedact_TriggerKeywordNotRedacted guards against a regression where
// "trigger_keyword" was redacted because isSensitiveKey did a substring
// match on "key" (matching the "key" inside "keyword").
func TestRedact_TriggerKeywordNotRedacted(t *testing.T) {
	cfg := defaultConfig()
	cfg.TriggerKeyword = "@knight"

	m := Redact(cfg)
	if m["trigger_keyword"] != "@knight" {
		t.Errorf("trigger_keyword = %v, want @knight (non-sensitive field untouched)", m["trigger_keyword"])
	}
}

func TestIsSensitiveKey(t *testing.T) {
	cases := []struct {
		key  string
		want bool
	}{
		{"trigger_keyword", false},
		{"keyword", false},
		{"model", false},
		{"api_key", true},
		{"apiKey", false}, // segment split is on "_"/"." only; camelCase is not split
		{"github_token", true},
		{"webhook_secret", true},
		{"password", true},
		{"config.key", true},
		{"config.secret.value", true},
		{"key", true},
		{"token", true},
	}
	for _, c := range cases {
		if got := isSensitiveKey(c.key); got != c.want {
			t.Errorf("isSensitiveKey(%q) = %v, want %v", c.key, got, c.want)
		}
	}
}

// TestRedactMap_HypotheticalSensitiveFields exercises the generic map/JSON
// path directly (Config has no sensitive fields today, so this simulates a
// future field shape) to confirm whole-segment matches on token/secret/key/
// password are redacted while a lookalike like trigger_keyword is not.
func TestRedactMap_HypotheticalSensitiveFields(t *testing.T) {
	m := map[string]any{
		"trigger_keyword": "@knight",
		"api_key":         "sk-ant-1234567890",
		"github_token":    "ghp_abcdefghij",
		"webhook_secret":  "whsec_0000012345",
		"nested": map[string]any{
			"db_password": "hunter2pass",
			"model":       "gpt-5",
		},
	}

	redactMap(m)

	if m["trigger_keyword"] != "@knight" {
		t.Errorf("trigger_keyword = %v, want @knight (untouched)", m["trigger_keyword"])
	}
	if m["api_key"] != "****7890" {
		t.Errorf("api_key = %v, want ****7890", m["api_key"])
	}
	if m["github_token"] != "****ghij" {
		t.Errorf("github_token = %v, want ****ghij", m["github_token"])
	}
	if m["webhook_secret"] != "****2345" {
		t.Errorf("webhook_secret = %v, want ****2345", m["webhook_secret"])
	}
	nested := m["nested"].(map[string]any)
	if nested["db_password"] != "****pass" {
		t.Errorf("nested.db_password = %v, want ****pass", nested["db_password"])
	}
	if nested["model"] != "gpt-5" {
		t.Errorf("nested.model = %v, want gpt-5 (untouched)", nested["model"])
	}
}

func TestRedactString(t *testing.T) {
	if got := redactString("sk-ant-1234567890"); got != "****7890" {
		t.Errorf("redactString(long) = %q, want ****7890", got)
	}
	if got := redactString("ab"); got != "****" {
		t.Errorf("redactString(short) = %q, want ****", got)
	}
}
