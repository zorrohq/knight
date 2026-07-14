package config

import (
	"fmt"
	"strconv"
	"strings"
)

// topLevelKeys lists every dot-notation key Get/Set accept, in the order
// they're presented in error messages.
var topLevelKeys = []string{
	"trigger_keyword",
	"poll_interval_seconds",
	"concurrency",
	"harness",
	"harness_extra_args",
	"model",
	"provider",
	"model_low",
	"temperature",
	"max_steps",
	"command_timeout_seconds",
	"job_timeout_minutes",
	"max_attempts",
	"plan_mode",
	"base_branch",
	"git_user_name",
	"git_user_email",
	"bot_name",
	"bot_email",
}

// Get reads a dot-notation key such as "model" or "harness_extra_args". See
// package doc for the full key grammar.
func Get(c *Config, key string) (string, error) {
	switch key {
	case "trigger_keyword":
		return c.TriggerKeyword, nil
	case "poll_interval_seconds":
		return strconv.Itoa(c.PollIntervalSeconds), nil
	case "concurrency":
		return strconv.Itoa(c.Concurrency), nil
	case "harness":
		return c.Harness, nil
	case "harness_extra_args":
		return strings.Join(c.HarnessExtraArgs, ","), nil
	case "model":
		return c.Model, nil
	case "provider":
		return c.Provider, nil
	case "model_low":
		return c.ModelLow, nil
	case "temperature":
		return formatFloat(c.Temperature), nil
	case "max_steps":
		return strconv.Itoa(c.MaxSteps), nil
	case "command_timeout_seconds":
		return strconv.Itoa(c.CommandTimeoutSeconds), nil
	case "job_timeout_minutes":
		return strconv.Itoa(c.JobTimeoutMinutes), nil
	case "max_attempts":
		return strconv.Itoa(c.MaxAttempts), nil
	case "plan_mode":
		return strconv.FormatBool(c.PlanMode), nil
	case "base_branch":
		return c.BaseBranch, nil
	case "git_user_name":
		return c.GitUserName, nil
	case "git_user_email":
		return c.GitUserEmail, nil
	case "bot_name":
		return c.BotName, nil
	case "bot_email":
		return c.BotEmail, nil
	default:
		return "", unknownKeyError(key)
	}
}

// Set writes a dot-notation key, coercing value to the field's type
// (int/float/bool/[]string) and validating enums (provider, harness).
// Unknown keys return an error listing the valid ones.
func Set(c *Config, key, value string) error {
	switch key {
	case "trigger_keyword":
		c.TriggerKeyword = value
	case "poll_interval_seconds":
		n, err := parseInt(key, value)
		if err != nil {
			return err
		}
		c.PollIntervalSeconds = n
	case "concurrency":
		n, err := parseInt(key, value)
		if err != nil {
			return err
		}
		c.Concurrency = n
	case "harness":
		if err := validateHarness(value); err != nil {
			return err
		}
		c.Harness = value
	case "harness_extra_args":
		c.HarnessExtraArgs = parseStringSlice(value)
	case "model":
		c.Model = value
	case "provider":
		if err := validateProvider(value); err != nil {
			return err
		}
		c.Provider = value
	case "model_low":
		c.ModelLow = value
	case "temperature":
		f, err := parseFloat(key, value)
		if err != nil {
			return err
		}
		c.Temperature = f
	case "max_steps":
		n, err := parseInt(key, value)
		if err != nil {
			return err
		}
		c.MaxSteps = n
	case "command_timeout_seconds":
		n, err := parseInt(key, value)
		if err != nil {
			return err
		}
		c.CommandTimeoutSeconds = n
	case "job_timeout_minutes":
		n, err := parseInt(key, value)
		if err != nil {
			return err
		}
		c.JobTimeoutMinutes = n
	case "max_attempts":
		n, err := parseInt(key, value)
		if err != nil {
			return err
		}
		c.MaxAttempts = n
	case "plan_mode":
		b, err := parseBool(key, value)
		if err != nil {
			return err
		}
		c.PlanMode = b
	case "base_branch":
		c.BaseBranch = value
	case "git_user_name":
		c.GitUserName = value
	case "git_user_email":
		c.GitUserEmail = value
	case "bot_name":
		c.BotName = value
	case "bot_email":
		c.BotEmail = value
	default:
		return unknownKeyError(key)
	}
	return nil
}

// parseStringSlice splits a comma-separated dot-path value into a string
// slice, trimming whitespace around each element and dropping empty
// elements. An empty input yields a nil slice.
func parseStringSlice(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validateProvider(v string) error {
	switch v {
	case "", "openai", "anthropic", "google-genai":
		return nil
	default:
		return fmt.Errorf("invalid provider %q — must be one of: openai, anthropic, google-genai (or empty)", v)
	}
}

func validateHarness(v string) error {
	switch v {
	case "claude", "pi":
		return nil
	default:
		return fmt.Errorf("invalid harness %q — must be one of: claude, pi", v)
	}
}

func unknownKeyError(key string) error {
	return fmt.Errorf("unknown config key %q — valid keys: %s", key, strings.Join(topLevelKeys, ", "))
}

func parseInt(key, value string) (int, error) {
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q for %q — expected an integer", value, key)
	}
	return n, nil
}

func parseFloat(key, value string) (float64, error) {
	f, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q for %q — expected a number", value, key)
	}
	return f, nil
}

func parseBool(key, value string) (bool, error) {
	b, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("invalid value %q for %q — expected true or false", value, key)
	}
	return b, nil
}

func formatFloat(f float64) string {
	return strconv.FormatFloat(f, 'g', -1, 64)
}
