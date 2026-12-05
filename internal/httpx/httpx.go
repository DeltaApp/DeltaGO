// Package httpx holds the Gin middleware and helpers shared by all routes.
package httpx

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/auth"
	"deltaapp.net/server/internal/metrics"
	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/ratelimit"
)

const (
	userKey    = "delta.user"
	sessionKey = "delta.session"
)

// MaxBodyBytes is the largest accepted request body (25 MiB).
const MaxBodyBytes = 25 << 20

// Fail writes the standard error body: {"message": "<status text>"}.
func Fail(c *gin.Context, code int) {
	c.JSON(code, gin.H{"message": http.StatusText(code)})
}

// FailMsg writes an error body with a custom message.
func FailMsg(c *gin.Context, code int, msg string) {
	c.JSON(code, gin.H{"message": msg})
}

// CurrentUser returns the authenticated user of this request, or nil.
func CurrentUser(c *gin.Context) *model.User {
	v, ok := c.Get(userKey)
	if !ok {
		return nil
	}
	u, _ := v.(*model.User)
	return u
}

// CurrentSessionID returns the id of the session the request's access token
// belongs to, or "" (no token, or a legacy one-year token).
func CurrentSessionID(c *gin.Context) string {
	v, _ := c.Get(sessionKey)
	id, _ := v.(string)
	return id
}

// Authenticate reads the Authorization header. A request with no header goes
// through unauthenticated (routes decide whether that is allowed); a header
// that is not a Bearer token is rejected, and a Bearer token that is invalid
// simply leaves the request unauthenticated.
func Authenticate(a *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		if h := c.GetHeader("Authorization"); h != "" {
			typ, token, _ := strings.Cut(h, " ")
			if typ != "Bearer" {
				Fail(c, http.StatusUnauthorized)
				c.Abort()
				return
			}
			if token != "" {
				if u, claims := a.Resolve(c.Request.Context(), token); u != nil && !(u.Disabled && u.Deleted) {
					c.Set(userKey, u)
					c.Set(sessionKey, claims.SessionID)
				}
			}
		}
		c.Next()
	}
}

var limiterSeq atomic.Int64

// RateLimit allows perMinute requests per minute per user (or per client IP
// for unauthenticated requests). Every call creates an independent limiter,
// so each route has its own budget. perMinute <= 0 disables the route.
func RateLimit(perMinute int) gin.HandlerFunc {
	l := ratelimit.New(perMinute, time.Minute)
	// Same number on every instance of one build: routes register in the same order.
	id := strconv.FormatInt(limiterSeq.Add(1), 10)
	return func(c *gin.Context) {
		key := "ip:" + ratelimit.IPKey(c.ClientIP())
		if u := CurrentUser(c); u != nil {
			key = "user:" + u.ID
		}
		allowed, decided := false, false
		if sh := ratelimit.SharedBackend(); sh != nil && perMinute > 0 {
			// one budget for the whole cluster, per route and caller
			rk := "r" + id + "|" + key
			if ok, err := sh.Allow(c.Request.Context(), rk, perMinute, time.Minute); err == nil {
				allowed, decided = ok, true
			}
		}
		if !decided {
			allowed = l.Allow(key) // no shared counter, or it is unreachable
		}
		if !allowed {
			Fail(c, http.StatusTooManyRequests)
			c.Abort()
			return
		}
		c.Next()
	}
}

// CORS allows any origin with credentials.
func CORS(credentialOrigins []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if origin := c.GetHeader("Origin"); origin != "" {
			h := c.Writer.Header()
			// The API is public and authenticates with a Bearer header, so any
			// origin may call it. Cookies are another matter: a page may send
			// and read credentialed requests only if its origin was listed in
			// AUTH_ALLOWED_ORIGINS. Reflecting every origin together with
			// credentials would let any website use a visitor's refresh cookie.
			h.Set("Access-Control-Allow-Origin", origin)
			if auth.OriginAllowed(credentialOrigins, origin) {
				h.Set("Access-Control-Allow-Credentials", "true")
			}
			h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Delta-Device, X-Delta-CSRF")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, PATCH")
			h.Add("Vary", "Origin")
			if c.Request.Method == http.MethodOptions {
				c.AbortWithStatus(http.StatusNoContent)
				return
			}
		}
		c.Next()
	}
}

// BodyLimit caps the request body size.
func BodyLimit(n int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, n)
		c.Next()
	}
}

// API versioning. Every API route lives under "/<APIVersion>". Requests
// without a version prefix are served as the default version (see
// routes.Handler), and every response says which version answered.
const (
	APIVersion     = "v1"
	VersionHeader  = "X-Delta-API-Version"
	versionPathPre = "/" + APIVersion
)

// SupportedAPIVersions lists the versions this server answers, newest first.
var SupportedAPIVersions = []string{APIVersion}

// VersionHeaderMW adds the API version header to every response.
func VersionHeaderMW() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header(VersionHeader, APIVersion)
		c.Next()
	}
}

// DeviceHeader names the request header that says which registered device is calling.
const DeviceHeader = "X-Delta-Device"

// RequireStaff rejects callers who are not signed in (401) or not staff (403).
func RequireStaff(c *gin.Context) {
	u := CurrentUser(c)
	if u == nil {
		Fail(c, http.StatusUnauthorized)
		c.Abort()
		return
	}
	if u.Roles&model.RoleStaff == 0 {
		Fail(c, http.StatusForbidden)
		c.Abort()
		return
	}
	c.Next()
}

// ServerError logs err and answers 500 without leaking details to the client.
func ServerError(c *gin.Context, err error) {
	slog.Error("request failed", "method", c.Request.Method, "path", c.FullPath(), "err", err)
	Fail(c, http.StatusInternalServerError)
}

// RouteLabel turns a Gin route pattern into a metrics label value:
// "/v1/channels/:channelId/messages" becomes "channels.channelId.messages".
func RouteLabel(full string) string {
	full = strings.TrimPrefix(full, versionPathPre)
	full = strings.NewReplacer("/", ".", ":", "").Replace(strings.Trim(full, "/"))
	switch {
	case full == "":
		return "root"
	case len(full) > 32:
		return full[:32]
	}
	return full
}

// Metrics records request counts and durations. Requests that match no route
// are all counted under the single route label "unmatched", so scanners
// cannot create new series. WebSocket upgrades are counted but not timed.
func Metrics(m *metrics.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		if m == nil {
			c.Next()
			return
		}
		start := time.Now()
		c.Next()

		route := "unmatched"
		if full := c.FullPath(); full != "" {
			route = RouteLabel(full)
		}
		status := c.Writer.Status()
		class := strconv.Itoa(status/100) + "xx"
		method := c.Request.Method
		switch method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			method = "other"
		}
		m.Inc(metrics.HTTPRequests, "method", method, "route", route, "status_class", class)
		if status != http.StatusSwitchingProtocols && route != "ws" {
			m.ObserveSince(metrics.HTTPDuration, start, "route", route)
		}
	}
}

// CountAuth records the outcome of a sign-in or registration attempt from the
// status the handler ended up writing. Call it with defer at the top of the
// handler.
func CountAuth(m *metrics.Registry, c *gin.Context, kind string) {
	outcome := "error"
	if st := c.Writer.Status(); st >= 200 && st < 300 {
		outcome = "ok"
	}
	m.Inc(metrics.AuthRequests, "kind", kind, "outcome", outcome)
}
