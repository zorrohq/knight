package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
)

// Load reads config.json, merges it over the documented defaults, and
// returns the fully-populated Config. A missing file is not an error — it
// just means "all defaults". Problems are split into two buckets, per
// docs/core.md's config validation model:
//
//   - warnings: unknown JSON fields and soft range issues (e.g. temperature
//     outside [0,2], or provider empty while harness is "pi") that don't stop
//     Knight from starting.
//   - errors: malformed JSON, invalid provider, invalid harness, poll
//     interval < 10, or concurrency out of [1,4].
func Load(p Paths) (*Config, []string, error) {
	cfg := defaultConfig()

	data, err := os.ReadFile(p.ConfigFile())
	switch {
	case errors.Is(err, os.ErrNotExist):
		return cfg, nil, nil
	case err != nil:
		return nil, nil, fmt.Errorf("reading config file %s: %w — check filesystem permissions", p.ConfigFile(), err)
	}

	// Unmarshal onto the already-defaulted struct: encoding/json only
	// overwrites fields present in the JSON, so absent fields keep their
	// defaults.
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, nil, fmt.Errorf(
			"parsing config file %s: %w — fix the JSON syntax or remove the file to reset to defaults",
			p.ConfigFile(), err,
		)
	}

	var warnings []string
	warnings = append(warnings, unknownFieldWarnings(data)...)

	rangeWarnings, err := validateConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	warnings = append(warnings, rangeWarnings...)

	return cfg, warnings, nil
}

// unknownFieldWarnings reports top-level JSON keys in data that don't map to
// a known Config field, so operators are told about typos instead of having
// them silently ignored.
func unknownFieldWarnings(data []byte) []string {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		// Already validated as parseable above; if this somehow fails,
		// don't fail Load over it — just skip the unknown-field check.
		return nil
	}

	known := topLevelJSONFields()
	var unknown []string
	for key := range raw {
		if !known[key] {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)

	warnings := make([]string, 0, len(unknown))
	for _, key := range unknown {
		warnings = append(warnings, fmt.Sprintf("unknown config field %q (ignored)", key))
	}
	return warnings
}

// topLevelJSONFields derives the set of valid top-level config.json keys
// from Config's json tags, so this list can't drift from the struct.
func topLevelJSONFields() map[string]bool {
	t := reflect.TypeOf(Config{})
	fields := make(map[string]bool, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		fields[name] = true
	}
	return fields
}

// validateConfig applies the hard-error / soft-warning split documented on
// Load.
func validateConfig(c *Config) ([]string, error) {
	if err := validateProvider(c.Provider); err != nil {
		return nil, err
	}
	if err := validateHarness(c.Harness); err != nil {
		return nil, err
	}

	if c.PollIntervalSeconds < 10 {
		return nil, fmt.Errorf(
			"poll_interval_seconds %d is below the minimum of 10 — run 'knight config set poll_interval_seconds 30' to fix",
			c.PollIntervalSeconds,
		)
	}

	if c.Concurrency < 1 || c.Concurrency > 4 {
		return nil, fmt.Errorf(
			"concurrency %d is out of range [1,4] — run 'knight config set concurrency <1-4>' to fix",
			c.Concurrency,
		)
	}

	var warnings []string
	if c.Temperature < 0 || c.Temperature > 2 {
		warnings = append(warnings, fmt.Sprintf(
			"temperature %v is outside the recommended range [0,2]", c.Temperature,
		))
	}
	if c.Harness == "pi" && c.Provider == "" {
		warnings = append(warnings, "provider is empty while harness is \"pi\" — commit-message generation will fall back; run 'knight config set provider <openai|anthropic|google-genai>' to enable it")
	}

	return warnings, nil
}
