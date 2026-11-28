package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func validEnv() map[string]string {
	return map[string]string{
		"API_ORIGIN":    "api.example.com",
		"TENOR_API_KEY": "tenor-key",
		"DATABASE_URL":  "postgres://u:p@localhost:5432/delta",
		"REDIS_URL":     "redis://localhost:6379/1",
		"JWT_SECRET":    strings.Repeat("s", 32),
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
	for _, key := range []string{"API_ORIGIN", "TENOR_API_KEY", "DATABASE_URL", "REDIS_URL", "JWT_SECRET"} {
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
