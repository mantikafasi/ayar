package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Loaded is a checked config file with its API key.
type Loaded struct {
	*Config
	Path     string
	APIKey   string
	Warnings []string
}

// Load reads, permission-checks and validates the config file, and finds the
// API key (env AYAR_KEY, then key_file, then key).
//
// It refuses a config file that other users could change: whoever can write
// it decides what the agent runs.
func Load(path string) (*Loaded, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := checkConfigPerms(abs); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, err
	}
	l := &Loaded{Config: cfg, Path: abs, Warnings: cfg.Warnings()}
	switch {
	case os.Getenv("AYAR_KEY") != "":
		l.APIKey = strings.TrimSpace(os.Getenv("AYAR_KEY"))
	case cfg.KeyFile != "":
		b, err := os.ReadFile(cfg.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("key_file: %w", err)
		}
		l.APIKey = strings.TrimSpace(string(b))
		if l.APIKey == "" {
			return nil, fmt.Errorf("key_file: %s is empty", cfg.KeyFile)
		}
		if st, err := os.Stat(cfg.KeyFile); err == nil && st.Mode().Perm()&0o077 != 0 {
			l.Warnings = append(l.Warnings, fmt.Sprintf("key_file: %s is readable by other users (mode %04o); chmod 600 it", cfg.KeyFile, st.Mode().Perm()))
		}
	case cfg.Key != "":
		l.APIKey = cfg.Key
		if st, err := os.Stat(abs); err == nil && st.Mode().Perm()&0o004 != 0 {
			l.Warnings = append(l.Warnings, fmt.Sprintf("config: holds the API key but is readable by every user (mode %04o); chmod 600 it or use key_file", st.Mode().Perm()))
		}
	default:
		return nil, errors.New("no API key: set AYAR_KEY, key_file or key")
	}
	if !strings.HasPrefix(l.APIKey, "ayk_") {
		l.Warnings = append(l.Warnings, "the API key does not look like an app key (ayk_...)")
	}
	return l, nil
}
