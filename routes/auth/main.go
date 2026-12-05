package auth

import (
	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/httpx"
)

// AddAuthRoutes registers /auth/register, /auth/login, /auth/refresh and
// /auth/logout. These run before token authentication, so their rate limits
// are per client IP.
func AddAuthRoutes(g *gin.RouterGroup, d *app.Deps) {
	authGroup := g.Group("/auth")
	{
		authGroup.POST("/register", httpx.RateLimit(10), registerHandler(d))
		authGroup.POST("/login", httpx.RateLimit(20), loginHandler(d))
		authGroup.POST("/refresh", httpx.RateLimit(60), refreshHandler(d))
		authGroup.POST("/logout", httpx.RateLimit(60), logoutHandler(d))
	}
}
