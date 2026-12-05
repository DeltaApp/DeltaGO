package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/httpx"
)

// addClusterRoutes registers the staff view of the cluster.
func addClusterRoutes(g *gin.RouterGroup, d *app.Deps) {
	g.GET("/admin/cluster", httpx.RateLimit(30), httpx.RequireStaff, listClusterNodes(d))
}

// listClusterNodes shows every instance the registry knows, so staff can see
// which instances run, their worker numbers and addresses.
func listClusterNodes(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		nodes, err := d.Cluster.Nodes(c.Request.Context())
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"self": d.Cluster.Self(), "nodes": nodes})
	}
}
