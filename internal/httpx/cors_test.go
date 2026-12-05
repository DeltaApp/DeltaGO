package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func corsRequest(t *testing.T, allowed []string, method, origin string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(CORS(allowed))
	r.POST("/x", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	req := httptest.NewRequest(method, "/x", nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestCORSCredentialsOnlyForListedOrigins(t *testing.T) {
	allowed := []string{"https://app.example.com"}

	rec := corsRequest(t, allowed, http.MethodPost, "https://app.example.com")
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Errorf("listed origin: %v", rec.Header())
	}

	// any other site may still call the API with a Bearer token, but without cookies
	rec = corsRequest(t, allowed, http.MethodPost, "https://evil.example.net")
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://evil.example.net" {
		t.Errorf("public API must stay open to other origins: %v", rec.Header())
	}
	if rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Error("credentials must not be allowed for an unlisted origin")
	}
}

func TestCORSNoCredentialsWhenNothingListed(t *testing.T) {
	rec := corsRequest(t, nil, http.MethodPost, "https://app.example.com")
	if rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Error("credentials allowed with an empty list")
	}
}

func TestCORSPreflightAllowsCSRFHeader(t *testing.T) {
	rec := corsRequest(t, []string{"https://app.example.com"}, http.MethodOptions, "https://app.example.com")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status %d", rec.Code)
	}
	if h := rec.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(strings.ToLower(h), "x-delta-csrf") {
		t.Errorf("Allow-Headers %q lacks X-Delta-CSRF", h)
	}
}
