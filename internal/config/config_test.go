package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func validEnv() map[string]string {
	return map[string]string{
		"API_ORIGIN":   "api.example.com",
		"GIF_API_KEY":  "tenor-key",
		"DATABASE_URL": "postgres://u:p@localhost:5432/delta",
		"REDIS_URL":    "redis://localhost:6379/1",
		"JWT_SECRET":   strings.Repeat("s", 32),
	}
}

func TestLoadValidWithDefaults(t *testing.T) {
	cfg, err := Load(env(validEnv()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Port != "7831" {
		t.Errorf("default port = %q, want 7831", cfg.Port)
	}
	if cfg.DefaultGuildID != "" {
		t.Errorf("default guild should be optional/empty, got %q", cfg.DefaultGuildID)
	}
}

func TestLoadReportsEveryMissingVariable(t *testing.T) {
	_, err := Load(env(map[string]string{}))
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"API_ORIGIN", "DATABASE_URL", "REDIS_URL", "JWT_SECRET"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error should mention %s: %v", key, err)
		}
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	cases := map[string]map[string]string{
		"short secret":    {"JWT_SECRET": "short"},
		"bad port":        {"PORT": "99999"},
		"non numeric":     {"PORT": "http"},
		"origin w scheme": {"API_ORIGIN": "https://api.example.com"},
		"mongo url":       {"DATABASE_URL": "mongodb://localhost/delta"},
		"http redis":      {"REDIS_URL": "http://localhost:6379"},
		"bad gif url":     {"GIF_BASE_URL": "ftp://example.com"},
		"bad gif flag":    {"GIF_ENABLED": "maybe"},
		"short token":     {"DELTA_METRICS_TOKEN": "short"},
		"bad remote flag": {"DELTA_METRICS_ALLOW_REMOTE": "sure"},
		"long name":       {"SERVER_NAME": strings.Repeat("n", 41)},
		"neg retention":   {"DM_RETENTION_DAYS": "-1"},
		"big retention":   {"DM_RETENTION_DAYS": "99999"},
		"text retention":  {"DM_RETENTION_DAYS": "week"},
		"short access":    {"AUTH_ACCESS_TTL": "10s"},
		"long access":     {"AUTH_ACCESS_TTL": "48h"},
		"text access":     {"AUTH_ACCESS_TTL": "soon"},
		"zero idle":       {"AUTH_SESSION_IDLE_DAYS": "0"},
		"max < idle":      {"AUTH_SESSION_IDLE_DAYS": "30", "AUTH_SESSION_MAX_DAYS": "7"},
		"wildcard origin": {"AUTH_ALLOWED_ORIGINS": "*"},
		"http origin":     {"AUTH_ALLOWED_ORIGINS": "http://app.example.com"},
		"bad samesite":    {"AUTH_COOKIE_SAMESITE": "sometimes"},
		"none insecure":   {"AUTH_COOKIE_SAMESITE": "none", "AUTH_COOKIE_SECURE": "false"},
		"relative path":   {"AUTH_COOKIE_PATH": "v1/auth"},
	}
	for name, override := range cases {
		e := validEnv()
		for k, v := range override {
			e[k] = v
		}
		if _, err := Load(env(e)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := "# comment\n\nDELTA_TEST_A=one\nexport DELTA_TEST_B=\"two words\"\nDELTA_TEST_C='three'\nDELTA_TEST_EXISTING=from-file\nbroken line\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DELTA_TEST_EXISTING", "from-env")
	for _, k := range []string{"DELTA_TEST_A", "DELTA_TEST_B", "DELTA_TEST_C"} {
		os.Unsetenv(k)
		t.Cleanup(func() { os.Unsetenv(k) })
	}

	if err := LoadDotEnv(path); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"DELTA_TEST_A":        "one",
		"DELTA_TEST_B":        "two words",
		"DELTA_TEST_C":        "three",
		"DELTA_TEST_EXISTING": "from-env", // real env wins
	}
	for k, v := range want {
		if got := os.Getenv(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

func TestLoadDotEnvMissingFileIsFine(t *testing.T) {
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "nope.env")); err != nil {
		t.Fatalf("missing file should not be an error: %v", err)
	}
}

func TestLoadGIFAndMetricsDefaults(t *testing.T) {
	e := validEnv()
	cfg, err := Load(env(e))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ServerName != "Delta" || !cfg.GIF.Enabled || cfg.GIF.APIKey != "tenor-key" || cfg.GIF.Provider != "Tenor" {
		t.Errorf("GIF_API_KEY should enable the default provider: %+v", cfg.GIF)
	}
	if cfg.MetricsAddr != "" {
		t.Error("metrics must be off by default")
	}

	delete(e, "GIF_API_KEY")
	cfg, err = Load(env(e))
	if err != nil || cfg.GIF.Enabled {
		t.Fatalf("no key: GIF should load disabled, got %v %+v", err, cfg.GIF)
	}

	e["DELTA_METRICS_ADDR"] = "127.0.0.1:9464"
	e["DELTA_METRICS_ALLOW_REMOTE"] = "1"
	e["DELTA_METRICS_TOKEN"] = strings.Repeat("t", 16)
	e["SERVER_NAME"] = "My Server"
	cfg, err = Load(env(e))
	if err != nil || cfg.MetricsAddr != "127.0.0.1:9464" || !cfg.MetricsAllowRemote || cfg.MetricsToken == "" || cfg.ServerName != "My Server" {
		t.Fatalf("metrics/server name not loaded: %v %+v", err, cfg)
	}
}

func TestLoadDMRetention(t *testing.T) {
	e := validEnv()
	e["DM_RETENTION_DAYS"] = "30"
	cfg, err := Load(env(e))
	if err != nil || cfg.DMRetentionDays != 30 {
		t.Fatalf("got %v, %v", cfg, err)
	}
}

func TestAuthDefaults(t *testing.T) {
	cfg, err := Load(env(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuthAccessTTL != 10*time.Minute || cfg.AuthIdleTTL != 30*24*time.Hour || cfg.AuthMaxTTL != 90*24*time.Hour {
		t.Errorf("lifetimes: %v %v %v", cfg.AuthAccessTTL, cfg.AuthIdleTTL, cfg.AuthMaxTTL)
	}
	if len(cfg.AuthAllowedOrigins) != 0 {
		t.Errorf("cookie sessions must be off by default, origins = %v", cfg.AuthAllowedOrigins)
	}
	if !cfg.AuthCookieSecure || cfg.AuthCookieSameSite != "strict" || cfg.AuthCookiePath != "/v1/auth" {
		t.Errorf("defaults: %+v", cfg)
	}
}

func TestAuthOverrides(t *testing.T) {
	e := validEnv()
	e["AUTH_ACCESS_TTL"] = "5m"
	e["AUTH_SESSION_IDLE_DAYS"] = "7"
	e["AUTH_SESSION_MAX_DAYS"] = "14"
	e["AUTH_ALLOWED_ORIGINS"] = "https://app.example.com, http://localhost:1420"
	e["AUTH_COOKIE_SAMESITE"] = "Lax"
	cfg, err := Load(env(e))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuthAccessTTL != 5*time.Minute || cfg.AuthIdleTTL != 7*24*time.Hour || cfg.AuthMaxTTL != 14*24*time.Hour {
		t.Errorf("lifetimes: %v %v %v", cfg.AuthAccessTTL, cfg.AuthIdleTTL, cfg.AuthMaxTTL)
	}
	if len(cfg.AuthAllowedOrigins) != 2 || cfg.AuthCookieSameSite != "lax" {
		t.Errorf("overrides: %+v", cfg)
	}
}

func TestNSFWScannerConfiguration(t *testing.T) {
	e := validEnv()
	e["NSFW_SCANNER_URL"] = "http://nsfw-scanner:8090"
	cfg, err := Load(env(e))
	if err != nil || cfg.NSFWScannerURL != "http://nsfw-scanner:8090" {
		t.Fatalf("scanner URL not loaded: cfg=%+v err=%v", cfg, err)
	}
	for _, bad := range []string{"ftp://scanner:8090", "http:///missing-host", "http://user:pass@scanner:8090"} {
		e["NSFW_SCANNER_URL"] = bad
		if _, err := Load(env(e)); err == nil {
			t.Errorf("expected invalid scanner URL %q to fail", bad)
		}
	}
}
