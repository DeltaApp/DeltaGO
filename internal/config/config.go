// Package config loads and validates the process configuration from the
// environment so the server fails fast on a bad deployment.
package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Config is the validated runtime configuration.
type Config struct {
	Port           string // listen port, default 7831
	APIOrigin      string // public host of this API, used in avatar URLs (no scheme)
	TenorAPIKey    string
	DatabaseURL    string // postgres:// URL
	RedisURL       string // redis:// URL; the db number is taken from the path
	JWTSecret      string // HMAC secret for auth tokens, >= 32 bytes
	DefaultGuildID string // optional: guild every new user joins automatically
}

// MinSecretLen is the minimum accepted JWT secret length in bytes.
const MinSecretLen = 32

// Load reads configuration through getenv (os.Getenv in production). All
// problems are reported together so they can be fixed in one pass.
func Load(getenv func(string) string) (*Config, error) {
	var errs []error
	get := func(key string) string { return strings.TrimSpace(getenv(key)) }
	required := func(key string) string {
		v := get(key)
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required", key))
		}
		return v
	}

	cfg := &Config{
		Port:           get("PORT"),
		APIOrigin:      required("API_ORIGIN"),
		TenorAPIKey:    required("TENOR_API_KEY"),
		DatabaseURL:    required("DATABASE_URL"),
		RedisURL:       required("REDIS_URL"),
		JWTSecret:      required("JWT_SECRET"),
		DefaultGuildID: get("DEFAULT_GUILD_ID"),
	}

	if cfg.Port == "" {
		cfg.Port = "7831"
	}
	if n, err := strconv.Atoi(cfg.Port); err != nil || n < 1 || n > 65535 {
		errs = append(errs, fmt.Errorf("PORT must be a number between 1 and 65535, got %q", cfg.Port))
	}
	if cfg.APIOrigin != "" && strings.ContainsAny(cfg.APIOrigin, "/") {
		errs = append(errs, errors.New("API_ORIGIN must be a bare host (e.g. api.example.com), without scheme or path"))
	}
	if cfg.DatabaseURL != "" && !hasPrefix(cfg.DatabaseURL, "postgres://", "postgresql://") {
		errs = append(errs, errors.New("DATABASE_URL must start with postgres:// or postgresql://"))
	}
	if cfg.RedisURL != "" && !hasPrefix(cfg.RedisURL, "redis://", "rediss://") {
		errs = append(errs, errors.New("REDIS_URL must start with redis:// or rediss://"))
	}
	if cfg.JWTSecret != "" && len(cfg.JWTSecret) < MinSecretLen {
		errs = append(errs, fmt.Errorf("JWT_SECRET must be at least %d bytes", MinSecretLen))
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return cfg, nil
}

func hasPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
