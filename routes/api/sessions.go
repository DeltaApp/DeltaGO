package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/httpx"
)

// addSessionRoutes registers the list of a user's signed-in clients and the
// way to end one. Creating, renewing and ending the caller's own session
// through its refresh token lives in routes/auth.
func addSessionRoutes(g *gin.RouterGroup, d *app.Deps) {
	g.GET("/auth/sessions", httpx.RateLimit(30), listSessions(d))
	g.DELETE("/auth/sessions/:sessionId", httpx.RateLimit(30), revokeSession(d))
}

// listSessions shows the caller's live sessions. "current" marks the one the
// request's access token belongs to (none for a legacy one-year token).
func listSessions(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		list, err := d.Store.UserSessions(c.Request.Context(), user.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		current := httpx.CurrentSessionID(c)
		out := make([]gin.H, 0, len(list))
		for _, s := range list {
			out = append(out, gin.H{
				"id":         s.ID,
				"mode":       s.Mode,
				"userAgent":  s.UserAgent,
				"createdAt":  s.CreatedAt,
				"lastUsedAt": s.LastUsedAt,
				"expiresAt":  s.ExpiresAt,
				"current":    current != "" && s.ID == current,
			})
		}
		c.JSON(http.StatusOK, gin.H{"sessions": out})
	}
}

// revokeSession ends one of the caller's sessions. Its refresh token stops
// working at once; access tokens already issued for it stay valid until they
// expire (AUTH_ACCESS_TTL, 10 minutes by default). Someone else's session is
// reported as not found.
func revokeSession(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		found, err := d.Store.RevokeSession(c.Request.Context(), user.ID, c.Param("sessionId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if !found {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		c.Status(http.StatusNoContent)
	}
}
