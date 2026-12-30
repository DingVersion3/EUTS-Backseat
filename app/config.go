package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Config is saved between runs.
type Config struct {
	Channel   string          `json:"channel"`
	PranksOn  bool            `json:"pranks2"` // new name, so old configs start with pranks off
	ScreamOn  bool            `json:"screamOn"`
	Pace      string          `json:"pace"` // gentle, normal, brutal
	Pranks    map[string]bool `json:"pranks"`
	Game      string          `json:"game"`      // where ETS2 is
	Installed string          `json:"installed"` // stamp of the last install
	path      string
}

func loadConfig(path string) *Config {
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			dir = "."
		}
		path = filepath.Join(dir, "Backseat", "config.json")
	}
	c := &Config{ScreamOn: true, Pace: "normal"}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, c)
	}
	if c.Pranks == nil {
		c.Pranks = map[string]bool{}
	}
	for _, p := range pranks {
		if _, ok := c.Pranks[p.ID]; !ok {
			c.Pranks[p.ID] = !p.Risky
		}
	}
	c.path = path
	return c
}

func (c *Config) save() error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(c.path, data, 0o644)
}

// pace scales the wait between prank votes.
func (c *Config) pace() float64 {
	switch c.Pace {
	case "gentle":
		return 1.8
	case "brutal":
		return 0.5
	}
	return 1
}
