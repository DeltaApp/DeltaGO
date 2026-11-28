package routes

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/ws"
	"deltaapp.net/server/routes/auth"
	gifroutes "deltaapp.net/server/routes/gif"
	"deltaapp.net/server/routes/v1"
)

// GetRoutes will create our routes of our entire application
// this way every group of routes can be defined in their own file
// so this one won't be so messy
func GetRoutes(r *gin.Engine, d *app.Deps) {
	r.Use(httpx.Metrics(d.Metrics), httpx.CORS(), httpx.BodyLimit(httpx.MaxBodyBytes))
	r.NoRoute(func(c *gin.Context) { httpx.Fail(c, http.StatusNotFound) })

	r.Any("/app", func(c *gin.Context) { c.Redirect(http.StatusFound, "https://s.ily.cat/") })
	r.Static("/images", "./public/images")
	r.GET("/ip", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })
	r.GET("/healthz", health(d))
	r.GET("/ws", ws.Handler(d.Auth, d.Store, d.Hub))

	gifroutes.AddGifRoutes(r, d)
	auth.AddAuthRoutes(r, d)

	// The API is served both under /v1 and at the root (default version).
	v1.AddV1Routes(r.Group("/v1", httpx.Authenticate(d.Auth)), d)
	v1.AddV1Routes(r.Group("/", httpx.Authenticate(d.Auth)), d)

	// Staff-only administration.
	gifroutes.AddAdminRoutes(r.Group("/v1", httpx.Authenticate(d.Auth)), d)
	gifroutes.AddAdminRoutes(r.Group("/", httpx.Authenticate(d.Auth)), d)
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
