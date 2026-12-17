package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Config is read from ~/.config/compozy-jev-labels/config.json. Every field is optional.
type Config struct {
	// Mode is active (write labels), shadow (log only) or off. Default active.
	Mode string `json:"mode"`
	// EnvFile is a dotenv file that holds OPENROUTER_API_KEY, read when the env var is absent.
	EnvFile string `json:"env_file"`
	// Model is the Jev model slug on OpenRouter. Default typesafe/jev-1.14.
	Model string `json:"model"`
	// BankFile is a private bank that replaces the embedded bank.json.
	// Use it for business names, clients and revenue facts that must stay private.
	BankFile string `json:"bank_file"`
	// DisableType turns the work call off. DisableOnMe turns the Needs me call off.
	DisableType bool `json:"disable_type"`
	DisableOnMe bool `json:"disable_on_me"`
}

func configPath() string {
	if p := os.Getenv("JEV_LABELS_CONFIG"); p != "" {
		return p
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "compozy-jev-labels", "config.json")
}

func stateDir() string {
	if p := os.Getenv("JEV_LABELS_STATE_DIR"); p != "" {
		return p
	}
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "compozy-jev-labels")
}

func loadConfig() (Config, error) {
	cfg := Config{Mode: "active"}
	raw, err := os.ReadFile(configPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return cfg, fmt.Errorf("read config: %w", err)
	}
	if err == nil {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", configPath(), err)
		}
	}
	if m := os.Getenv("JEV_LABELS_MODE"); m != "" {
		cfg.Mode = m
	}
	switch cfg.Mode {
	case "":
		cfg.Mode = "active"
	case "active", "shadow", "off":
	default:
		return cfg, fmt.Errorf("config: mode %q must be active, shadow or off", cfg.Mode)
	}
	return cfg, nil
}

// apiKey returns OPENROUTER_API_KEY from the environment or from cfg.EnvFile.
func (cfg Config) apiKey() string {
	if k := strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY")); k != "" {
		return k
	}
	if cfg.EnvFile == "" {
		return ""
	}
	f, err := os.Open(cfg.EnvFile)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(sc.Text()), "export "))
		if v, ok := strings.CutPrefix(line, "OPENROUTER_API_KEY="); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}
