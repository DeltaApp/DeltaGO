package tenor

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/httpx"
	tenorapi "deltaapp.net/server/internal/tenor"
)

const upstreamFailed = "Tenor API request failed"

// AddTenorRoutes registers the cached Tenor GIF proxy.
func AddTenorRoutes(r *gin.Engine, d *app.Deps) {
	g := r.Group("/tenor", httpx.RateLimit(30))
	{
		g.POST("", search(d))
		g.GET("", categories(d))
	}
}

// respond relays a Tenor result or a failure with the upstream status.
func respond(c *gin.Context, body []byte, err error) {
	if err == nil {
		c.Data(http.StatusOK, "application/json; charset=utf-8", body)
		return
	}
	status := http.StatusInternalServerError
	var ue *tenorapi.UpstreamError
	if errors.As(err, &ue) {
		status = ue.Status
	}
	c.JSON(status, upstreamFailed)
}

// search handles POST /tenor with either {"path": "/v2/search?..."} or
// {"query": "...", "next": "..."}.
func search(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body map[string]any
		if err := c.ShouldBindJSON(&body); err != nil || body == nil {
			c.JSON(http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
			return
		}
		ctx := c.Request.Context()

		// Explicit path: must be a clean /v2/search path.
		if path, ok := body["path"].(string); ok {
			if params, valid := tenorapi.ValidatePath(path); valid {
				data, err := d.Tenor.Search(ctx, params)
				respond(c, data, err)
				return
			}
		}

		query, _ := body["query"].(string)
		if query == "" {
			c.JSON(http.StatusBadRequest, "No query provided")
			return
		}
		next, _ := body["next"].(string)
		data, err := d.Tenor.Search(ctx, tenorapi.SearchQuery(query, next))
		respond(c, data, err)
	}
}

// categories handles GET /tenor: the featured GIF categories.
func categories(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		data, err := d.Tenor.Categories(c.Request.Context())
		respond(c, data, err)
	}
}
