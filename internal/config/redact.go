package config

import (
	"encoding/json"
	"strings"
)

// Redact returns c as a generic JSON-shaped map with any field whose name
// has a "_" or "."-delimited segment equal to "token", "secret", "key", or
// "password" masked to "****" + its last 4 characters. Matching is
// segment-based (not substring) so fields like trigger_keyword are left
// untouched while api_key, github_token, and webhook_secret are redacted.
// Config has no such fields today, but `config show` and any logging of
// config must go through this so a future field doesn't leak a secret by
// accident.
func Redact(c *Config) map[string]any {
	data, err := json.Marshal(c)
	if err != nil {
		// Config always marshals cleanly; fall back to an empty map rather
		// than panicking in library code.
		return map[string]any{}
	}

	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return map[string]any{}
	}

	redactMap(m)
	return m
}

func redactMap(m map[string]any) {
	for k, v := range m {
		if isSensitiveKey(k) {
			if s, ok := v.(string); ok {
				m[k] = redactString(s)
				continue
			}
		}
		switch vv := v.(type) {
		case map[string]any:
			redactMap(vv)
		case []any:
			for _, item := range vv {
				if im, ok := item.(map[string]any); ok {
					redactMap(im)
				}
			}
		}
	}
}

// sensitiveSegments are the whole-segment names (after splitting on "_" and
// ".") that mark a field as sensitive.
var sensitiveSegments = map[string]bool{
	"token":    true,
	"secret":   true,
	"key":      true,
	"password": true,
}

func isSensitiveKey(key string) bool {
	lk := strings.ToLower(key)
	for _, part := range strings.FieldsFunc(lk, func(r rune) bool {
		return r == '_' || r == '.'
	}) {
		if sensitiveSegments[part] {
			return true
		}
	}
	return false
}

func redactString(s string) string {
	if len(s) <= 4 {
		return "****"
	}
	return "****" + s[len(s)-4:]
}
