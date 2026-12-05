package routes

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/ws"
	api "deltaapp.net/server/routes/api"
	"deltaapp.net/server/routes/auth"
	gifroutes "deltaapp.net/server/routes/gif"
)

// GetRoutes will create our routes of our entire application
// this way every group of routes can be defined in their own file
// so this one won't be so messy
func GetRoutes(r *gin.Engine, d *app.Deps) {
	var credentialOrigins []string // web origins allowed to send cookies (d.Cfg is nil in some tests)
	if d.Cfg != nil {
		credentialOrigins = d.Cfg.AuthAllowedOrigins
	}
	r.Use(httpx.Metrics(d.Metrics), httpx.VersionHeaderMW(), httpx.CORS(credentialOrigins), httpx.BodyLimit(httpx.MaxBodyBytes))
	r.NoRoute(func(c *gin.Context) { httpx.Fail(c, http.StatusNotFound) })

	// Operational endpoints and static files are not versioned.
	r.Static("/images", "./public/images")
	r.GET("/healthz", health(d))

	// The API and the realtime socket live under the version prefix.
	v := r.Group("/" + httpx.APIVersion)
	v.GET("/ws", ws.Handler(d.Auth, d.Store, d.Hub))
	gifroutes.AddGifRoutes(v, d)
	auth.AddAuthRoutes(v, d)

	authed := v.Group("", httpx.Authenticate(d.Auth))
	api.AddRoutes(authed, d)
	gifroutes.AddAdminRoutes(authed, d)
}

// Handler serves r. A path with no version prefix is answered by the default
// version, so "/guilds/g1" and "/v1/guilds/g1" are the same request (and share
// one rate-limit budget). Unversioned paths are for convenience; clients that
// must keep working across versions should send the prefix.
func Handler(r *gin.Engine) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		p := req.URL.Path
		if p != "/healthz" && !strings.HasPrefix(p, "/images/") &&
			p != "/"+httpx.APIVersion && !strings.HasPrefix(p, "/"+httpx.APIVersion+"/") {
			r2 := new(http.Request)
			*r2 = *req
			u := *req.URL
			u.Path = "/" + httpx.APIVersion + p
			u.RawPath = ""
			r2.URL = &u
			req = r2
		}
		r.ServeHTTP(w, req)
	})
}

// health reports readiness: both PostgreSQL and Redis must answer.
func health(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if d.Store.Ping(ctx) != nil || d.Redis.Ping(ctx).Err() != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}
