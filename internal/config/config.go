// Package config reads ayar.toml (a flat subset of TOML) and AYAR_* env vars.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the server configuration.
type Config struct {
	Listen       string // address to listen on
	DataDir      string // holds ayar.db
	PublicURL    string // shown in the UI for app connection snippets
	HistoryDays  int    // change log retention
	MetricsDays  int    // metric sample retention
	TrustProxy   bool   // take the client IP from X-Forwarded-For (behind Caddy)
	SecureCookie bool   // mark cookies Secure (set when served over HTTPS)

	SecretKey     string        // base64 or hex key for secrets at rest; never logged
	SecretKeyFile string        // file holding the key; default <data_dir>/secret.key
	BackupEvery   time.Duration // scheduled backups into <data_dir>/backups; 0 = off
	BackupKeep    int           // scheduled backups kept
}

// Default returns the defaults.
func Default() Config {
	return Config{Listen: "127.0.0.1:8080", DataDir: "data", HistoryDays: 90, MetricsDays: 30, BackupKeep: 7}
}

// Load reads path (if it exists) and then applies env overrides.
func Load(path string) (Config, error) {
	c := Default()
	if path != "" {
		f, err := os.Open(path)
		switch {
		case err == nil:
			defer f.Close()
			if err := c.parse(f); err != nil {
				return c, fmt.Errorf("%s: %w", path, err)
			}
		case !os.IsNotExist(err):
			return c, err
		}
	}
	env := map[string]string{
		"listen": os.Getenv("AYAR_LISTEN"), "data_dir": os.Getenv("AYAR_DATA_DIR"),
		"public_url": os.Getenv("AYAR_PUBLIC_URL"), "history_days": os.Getenv("AYAR_HISTORY_DAYS"), "metrics_days": os.Getenv("AYAR_METRICS_DAYS"),
		"trust_proxy": os.Getenv("AYAR_TRUST_PROXY"), "secure_cookie": os.Getenv("AYAR_SECURE_COOKIE"),
		"secret_key": os.Getenv("AYAR_SECRET_KEY"), "secret_key_file": os.Getenv("AYAR_SECRET_KEY_FILE"),
		"backup_every": os.Getenv("AYAR_BACKUP_EVERY"), "backup_keep": os.Getenv("AYAR_BACKUP_KEEP"),
	}
	for k, v := range env {
		if v != "" {
			if err := c.set(k, v); err != nil {
				return c, fmt.Errorf("env: %w", err)
			}
		}
	}
	return c, nil
}

func (c *Config) parse(f *os.File) error {
	sc := bufio.NewScanner(f)
	line := 0
	for sc.Scan() {
		line++
		s := strings.TrimSpace(sc.Text())
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		k, v, ok := strings.Cut(s, "=")
		if !ok {
			return fmt.Errorf("line %d: expected key = value", line)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, `"`) {
			uq, err := strconv.Unquote(v[:strings.LastIndex(v, `"`)+1])
			if err != nil {
				return fmt.Errorf("line %d: %w", line, err)
			}
			v = uq
		} else if i := strings.Index(v, "#"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		if err := c.set(k, v); err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
	}
	return sc.Err()
}

func (c *Config) set(k, v string) error {
	switch k {
	case "listen":
		c.Listen = v
	case "data_dir":
		c.DataDir = v
	case "public_url":
		c.PublicURL = strings.TrimRight(v, "/")
	case "history_days":
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return errors.New("history_days must be a positive number")
		}
		c.HistoryDays = n
	case "metrics_days":
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return errors.New("metrics_days must be a positive number")
		}
		c.MetricsDays = n
	case "trust_proxy", "secure_cookie":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("%s must be true or false", k)
		}
		if k == "trust_proxy" {
			c.TrustProxy = b
		} else {
			c.SecureCookie = b
		}
	case "secret_key":
		c.SecretKey = v
	case "secret_key_file":
		c.SecretKeyFile = v
	case "backup_every":
		if v == "" || v == "0" || v == "off" {
			c.BackupEvery = 0
			break
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute {
			return errors.New("backup_every must be a duration of at least 1m (like 24h), or empty to turn scheduled backups off")
		}
		c.BackupEvery = d
	case "backup_keep":
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return errors.New("backup_keep must be a positive number")
		}
		c.BackupKeep = n
	default:
		return fmt.Errorf("unknown setting %q", k)
	}
	return nil
}
