// Package config loads and validates the process configuration from the
// environment so the server fails fast on a bad deployment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"deltaapp.net/server/internal/auth"
	"deltaapp.net/server/internal/cluster"
	"deltaapp.net/server/internal/gif"
	"deltaapp.net/server/internal/snowflake"
)

// Config is the validated runtime configuration.
type Config struct {
	Port           string       // listen port, default 7831
	APIOrigin      string       // public host of this API, used in avatar URLs (no scheme)
	ServerName     string       // display name returned by GET /info (default Delta)
	GIF            gif.Settings // baseline GIF provider; staff can override it at runtime
	NSFWScannerURL string       // optional private HTTP endpoint for image moderation

	// Metrics exporter (separate listener; off unless MetricsAddr is set).
	MetricsAddr        string
	MetricsAllowRemote bool
	MetricsToken       string // optional bearer token for the exporter
	DatabaseURL        string // postgres:// URL
	RedisURL           string // redis:// URL; the db number is taken from the path
	JWTSecret          string // HMAC secret for auth tokens, >= 32 bytes
	DefaultGuildID     string // optional: guild every new user joins automatically
	// DMRetentionDays deletes encrypted direct messages older than this many
	// days (0 keeps them until their sender-chosen expiry or forever).
	DMRetentionDays int

	// Clustering (all optional; see package cluster).
	NodeName      string // display name of this instance, default: host name
	AdvertiseAddr string // address other instances can reach this one at, default: detected
	WorkerID      int    // pin this instance to a worker slot 0-31, -1 = pick a free one

	// Sessions and tokens (all optional; see README "Sessions and tokens").
	AuthAccessTTL      time.Duration // lifetime of a session access token
	AuthIdleTTL        time.Duration // a session ends after this long without a refresh
	AuthMaxTTL         time.Duration // a session ends after this long in total
	AuthAllowedOrigins []string      // web origins that may use cookie sessions (empty = cookie sessions off)
	AuthCookieSecure   bool          // Secure attribute (and __Secure- name) of the refresh cookie
	AuthCookieSameSite string        // strict, lax or none
	AuthCookiePath     string        // Path of the refresh cookie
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
		ServerName:     get("SERVER_NAME"),
		MetricsAddr:    get("DELTA_METRICS_ADDR"),
		MetricsToken:   get("DELTA_METRICS_TOKEN"),
		DatabaseURL:    required("DATABASE_URL"),
		RedisURL:       required("REDIS_URL"),
		JWTSecret:      required("JWT_SECRET"),
		DefaultGuildID: get("DEFAULT_GUILD_ID"),
		NSFWScannerURL: get("NSFW_SCANNER_URL"),
	}

	if v := get("DM_RETENTION_DAYS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 3650 {
			errs = append(errs, fmt.Errorf("DM_RETENTION_DAYS must be a whole number from 0 to 3650, got %q", v))
		} else {
			cfg.DMRetentionDays = n
		}
	}

	cfg.NodeName = get("CLUSTER_NODE_NAME")
	cfg.AdvertiseAddr = cluster.NormalizeAddr(get("CLUSTER_ADVERTISE_ADDR"))
	cfg.WorkerID = -1
	if v := get("CLUSTER_WORKER_ID"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > snowflake.MaxWorker {
			errs = append(errs, fmt.Errorf("CLUSTER_WORKER_ID must be a whole number from 0 to %d, got %q", snowflake.MaxWorker, v))
		} else {
			cfg.WorkerID = n
		}
	}

	if err := loadAuth(cfg, get); err != nil {
		errs = append(errs, err)
	}

	if cfg.ServerName == "" {
		cfg.ServerName = "Delta"
	}
	if len(cfg.ServerName) > 40 {
		errs = append(errs, errors.New("SERVER_NAME must be at most 40 characters"))
	}
	if v := get("DELTA_METRICS_ALLOW_REMOTE"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("DELTA_METRICS_ALLOW_REMOTE must be 1/true or 0/false, got %q", v))
		}
		cfg.MetricsAllowRemote = b
	}
	if cfg.MetricsToken != "" && len(cfg.MetricsToken) < 16 {
		errs = append(errs, errors.New("DELTA_METRICS_TOKEN must be at least 16 characters"))
	}
	if g, err := gif.FromEnv(get); err != nil {
		errs = append(errs, err)
	} else {
		cfg.GIF = g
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
	if cfg.NSFWScannerURL != "" {
		u, err := url.ParseRequestURI(cfg.NSFWScannerURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			errs = append(errs, errors.New("NSFW_SCANNER_URL must be an http(s) URL with a host and no embedded credentials"))
		}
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

// loadAuth reads the session and token settings.
func loadAuth(cfg *Config, get func(string) string) error {
	var errs []error
	dur := func(name string, def, lo, hi time.Duration) time.Duration {
		v := get(name)
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < lo || d > hi {
			errs = append(errs, fmt.Errorf("%s must be a duration from %s to %s (for example %s), got %q", name, lo, hi, def, v))
			return def
		}
		return d
	}
	days := func(name string, def, lo, hi int) time.Duration {
		v := get(name)
		if v == "" {
			return time.Duration(def) * 24 * time.Hour
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			errs = append(errs, fmt.Errorf("%s must be a whole number of days from %d to %d, got %q", name, lo, hi, v))
			return time.Duration(def) * 24 * time.Hour
		}
		return time.Duration(n) * 24 * time.Hour
	}
	boolean := func(name string, def bool) bool {
		v := get(name)
		if v == "" {
			return def
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s must be 1/true or 0/false, got %q", name, v))
			return def
		}
		return b
	}

	cfg.AuthAccessTTL = dur("AUTH_ACCESS_TTL", 10*time.Minute, time.Minute, time.Hour)
	cfg.AuthIdleTTL = days("AUTH_SESSION_IDLE_DAYS", 30, 1, 365)
	cfg.AuthMaxTTL = days("AUTH_SESSION_MAX_DAYS", 90, 1, 730)
	if cfg.AuthMaxTTL < cfg.AuthIdleTTL {
		errs = append(errs, errors.New("AUTH_SESSION_MAX_DAYS must not be smaller than AUTH_SESSION_IDLE_DAYS"))
	}

	origins, err := auth.ParseOrigins(get("AUTH_ALLOWED_ORIGINS"))
	if err != nil {
		errs = append(errs, fmt.Errorf("AUTH_ALLOWED_ORIGINS: %w", err))
	}
	cfg.AuthAllowedOrigins = origins

	cfg.AuthCookieSecure = boolean("AUTH_COOKIE_SECURE", true)
	cfg.AuthCookieSameSite = strings.ToLower(get("AUTH_COOKIE_SAMESITE"))
	switch cfg.AuthCookieSameSite {
	case "":
		cfg.AuthCookieSameSite = "strict"
	case "strict", "lax", "none":
	default:
		errs = append(errs, fmt.Errorf("AUTH_COOKIE_SAMESITE must be strict, lax or none, got %q", get("AUTH_COOKIE_SAMESITE")))
	}
	if cfg.AuthCookieSameSite == "none" && !cfg.AuthCookieSecure {
		errs = append(errs, errors.New("AUTH_COOKIE_SAMESITE=none requires AUTH_COOKIE_SECURE=true"))
	}
	cfg.AuthCookiePath = get("AUTH_COOKIE_PATH")
	if cfg.AuthCookiePath == "" {
		cfg.AuthCookiePath = "/v1/auth"
	}
	if !strings.HasPrefix(cfg.AuthCookiePath, "/") {
		errs = append(errs, errors.New("AUTH_COOKIE_PATH must start with /"))
	}

	return errors.Join(errs...)
}
