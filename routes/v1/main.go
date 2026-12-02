// Package v1 contains the versioned REST API.
package v1

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
)

// AddV1Routes mounts every v1 route on g. The group is expected to already
// carry the Authenticate middleware.
func AddV1Routes(g *gin.RouterGroup, d *app.Deps) {
	addUserRoutes(g.Group("/users"), d)
	addGuildRoutes(g.Group("/guilds"), d)
	addDMRoutes(g.Group("/direct"), d)
	addMessageRoutes(g.Group("/channels"), d)
	addKeyRoutes(g, d)
	addReportRoutes(g, d)
}

// ceilDiv is integer division rounding up.
func ceilDiv(a, b int) int { return (a + b - 1) / b }

// intQuery parses a positive integer query parameter; invalid, zero or
// negative values give 0.
func intQuery(c *gin.Context, key string) int {
	n, err := strconv.Atoi(c.Query(key))
	if err != nil || n < 1 {
		return 0
	}
	return n
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
