package config

import (
	"encoding/json"
	"fmt"
)

// Save writes c to config.json atomically (tmp file + rename) with stable
// key ordering (json.MarshalIndent follows struct field order) and mode
// 0644 — config.json holds no secrets, see .env for those.
func Save(p Paths, c *Config) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}
	data = append(data, '\n')

	if err := atomicWrite(p.ConfigFile(), data, 0o644); err != nil {
		return fmt.Errorf("saving config file %s: %w", p.ConfigFile(), err)
	}
	return nil
}
