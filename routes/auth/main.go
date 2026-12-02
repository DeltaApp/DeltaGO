package auth

import (
	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/httpx"
)

// AddAuthRoutes registers /auth/register and /auth/login. These run before
// token authentication, so their rate limits are per client IP.
func AddAuthRoutes(g *gin.RouterGroup, d *app.Deps) {
	authGroup := g.Group("/auth")
	{
		authGroup.POST("/register", httpx.RateLimit(10), registerHandler(d))
		authGroup.POST("/login", httpx.RateLimit(20), loginHandler(d))
	}
}
