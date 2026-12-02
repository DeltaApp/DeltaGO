package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/httpx"
)

func TestHandlerMapsUnversionedPathsToDefaultVersion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(httpx.VersionHeaderMW())
	r.GET("/healthz", func(c *gin.Context) { c.String(http.StatusOK, "health") })
	r.GET("/v1/ping", func(c *gin.Context) { c.String(http.StatusOK, "pong "+c.FullPath()) })
	h := Handler(r)

	for _, tc := range []struct {
		path, body string
		code       int
	}{
		{"/v1/ping", "pong /v1/ping", 200},
		{"/ping", "pong /v1/ping", 200}, // default version
		{"/healthz", "health", 200},     // never versioned
		{"/v1/healthz", "", 404},        // not an API route
		{"/v2/ping", "", 404},           // unknown version is not rewritten into v1
		{"/nope", "", 404},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.code || (tc.body != "" && w.Body.String() != tc.body) {
			t.Errorf("%s: got %d %q, want %d %q", tc.path, w.Code, w.Body.String(), tc.code, tc.body)
		}
		if got := w.Header().Get(httpx.VersionHeader); got != "v1" {
			t.Errorf("%s: version header %q", tc.path, got)
		}
	}
}
