// Package gif exposes the GIF proxy used by the client's GIF picker, the
// server description at GET /info and the staff-only settings API.
package gif

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/gif"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/model"
)

// Endpoint is the path advertised in GET /info.
const Endpoint = "/gif"

// AddGifRoutes registers the proxy at /gif and at /tenor (the path older
// clients use when a server has no /info), plus GET /info.
func AddGifRoutes(r *gin.Engine, d *app.Deps) {
	for _, base := range []string{Endpoint, "/tenor"} {
		g := r.Group(base, httpx.RateLimit(30))
		g.POST("", search(d))
		g.GET("", categories(d))
	}
	r.GET("/info", info(d))
}

// AddAdminRoutes registers the staff-only GIF settings API on g, which must
// already run httpx.Authenticate.
func AddAdminRoutes(g *gin.RouterGroup, d *app.Deps) {
	a := g.Group("/admin/gif", httpx.RateLimit(30), requireStaff)
	a.GET("", func(c *gin.Context) { c.JSON(http.StatusOK, d.Gif.View()) })
	a.PATCH("", patchSettings(d))
	a.DELETE("", resetSettings(d))
}

func requireStaff(c *gin.Context) {
	u := httpx.CurrentUser(c)
	if u == nil {
		httpx.Fail(c, http.StatusUnauthorized)
		c.Abort()
		return
	}
	if u.Roles&model.RoleStaff == 0 {
		httpx.Fail(c, http.StatusForbidden)
		c.Abort()
		return
	}
	c.Next()
}

func info(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		enabled, provider := d.Gif.Info()
		g := gin.H{"enabled": enabled, "endpoint": Endpoint}
		if provider != "" {
			g["provider"] = provider
		}
		c.JSON(http.StatusOK, gin.H{"name": d.Cfg.ServerName, "gif": g})
	}
}

// respond relays a provider result, or a failure as a JSON string body (the
// shape the client already handles for this route).
func respond(c *gin.Context, body []byte, err error) {
	if err == nil {
		c.Data(http.StatusOK, "application/json; charset=utf-8", body)
		return
	}
	var ue *gif.UpstreamError
	switch {
	case errors.Is(err, gif.ErrDisabled):
		c.JSON(http.StatusServiceUnavailable, "GIF search is not enabled")
	case errors.Is(err, gif.ErrBadRequest):
		c.JSON(http.StatusBadRequest, "No query provided")
	case errors.As(err, &ue):
		c.JSON(ue.Status, "GIF provider request failed")
	default:
		httpx.ServerError(c, err)
	}
}

// search handles POST with {"query": "...", "next": "..."} or
// {"path": "/v2/search?...", "next": "..."}; next is always applied.
func search(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body struct {
			Path  string `json:"path"`
			Query string `json:"query"`
			Next  string `json:"next"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
			return
		}
		data, err := d.Gif.Search(c.Request.Context(), body.Path, body.Query, body.Next)
		respond(c, data, err)
	}
}

func categories(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		data, err := d.Gif.Categories(c.Request.Context())
		respond(c, data, err)
	}
}

func patchSettings(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var p gif.Patch
		dec := json.NewDecoder(c.Request.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			httpx.FailMsg(c, http.StatusBadRequest, "Invalid settings: "+err.Error())
			return
		}
		if err := d.Gif.Update(c.Request.Context(), p, httpx.CurrentUser(c).ID); err != nil {
			if errors.Is(err, gif.ErrBadRequest) {
				httpx.FailMsg(c, http.StatusBadRequest, err.Error())
				return
			}
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, d.Gif.View())
	}
}

func resetSettings(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := d.Gif.Reset(c.Request.Context()); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, d.Gif.View())
	}
}
