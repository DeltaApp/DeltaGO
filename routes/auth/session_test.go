package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"deltaapp.net/server/internal/config"
)

func testCfg() *config.Config {
	return &config.Config{AuthCookieSecure: true, AuthCookieSameSite: "strict", AuthCookiePath: "/v1/auth"}
}

func TestRefreshCookieAttributes(t *testing.T) {
	rec := httptest.NewRecorder()
	setRefreshCookie(rec, testCfg(), "dr1_token", 48*time.Hour)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies", len(cookies))
	}
	c := cookies[0]
	if c.Name != "__Secure-delta_rt" || c.Value != "dr1_token" {
		t.Errorf("name/value %q %q", c.Name, c.Value)
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/v1/auth" {
		t.Errorf("attributes: %+v", c)
	}
	if c.Domain != "" {
		t.Errorf("cookie must be host-only, Domain = %q", c.Domain)
	}
	if c.MaxAge != int((48 * time.Hour).Seconds()) {
		t.Errorf("MaxAge %d", c.MaxAge)
	}
}

func TestRefreshCookieDevelopmentSettings(t *testing.T) {
	cfg := testCfg()
	cfg.AuthCookieSecure = false
	cfg.AuthCookieSameSite = "lax"
	rec := httptest.NewRecorder()
	setRefreshCookie(rec, cfg, "dr1_token", time.Hour)
	c := rec.Result().Cookies()[0]
	if c.Name != "delta_rt" || c.Secure || c.SameSite != http.SameSiteLaxMode || !c.HttpOnly {
		t.Errorf("development cookie: %+v", c)
	}
}

func TestRefreshCookieNeverHasZeroLifetime(t *testing.T) {
	rec := httptest.NewRecorder()
	setRefreshCookie(rec, testCfg(), "dr1_token", -time.Minute) // already past expiry
	if c := rec.Result().Cookies()[0]; c.MaxAge < 1 {
		t.Errorf("MaxAge %d would delete or session-scope the cookie", c.MaxAge)
	}
}

func TestClearRefreshCookie(t *testing.T) {
	rec := httptest.NewRecorder()
	clearRefreshCookie(rec, testCfg())
	c := rec.Result().Cookies()[0]
	if c.Name != "__Secure-delta_rt" || c.Value != "" || c.MaxAge >= 0 || c.Path != "/v1/auth" || !c.HttpOnly {
		t.Errorf("clearing cookie: %+v", c)
	}
}

func TestSameSite(t *testing.T) {
	for in, want := range map[string]http.SameSite{
		"strict": http.SameSiteStrictMode, "lax": http.SameSiteLaxMode, "none": http.SameSiteNoneMode, "": http.SameSiteStrictMode,
	} {
		if got := sameSite(in); got != want {
			t.Errorf("sameSite(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestClipUserAgent(t *testing.T) {
	if got := clipUserAgent("Mozilla/5.0"); got != "Mozilla/5.0" {
		t.Errorf("short agent changed: %q", got)
	}
	long := strings.Repeat("é", 300)
	if got := clipUserAgent(long); len([]rune(got)) != 200 {
		t.Errorf("clipped to %d runes, want 200", len([]rune(got)))
	}
	if got := clipUserAgent("bad\xffbyte"); got != "badbyte" {
		t.Errorf("invalid UTF-8 not removed: %q", got)
	}
}
