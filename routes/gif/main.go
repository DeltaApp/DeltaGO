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
)

// Endpoint is the proxy path inside the versioned API.
const Endpoint = "/gif"

// AddGifRoutes registers the proxy at /gif, plus GET /info, on the versioned group g.
func AddGifRoutes(g *gin.RouterGroup, d *app.Deps) {
	p := g.Group(Endpoint, httpx.RateLimit(30))
	p.POST("", search(d))
	p.GET("", categories(d))
	g.GET("/info", info(d))
}

// AddAdminRoutes registers the staff-only GIF settings API on g, which must
// already run httpx.Authenticate.
func AddAdminRoutes(g *gin.RouterGroup, d *app.Deps) {
	a := g.Group("/admin/gif", httpx.RateLimit(30), httpx.RequireStaff)
	a.GET("", func(c *gin.Context) { c.JSON(http.StatusOK, d.Gif.View()) })
	a.PATCH("", patchSettings(d))
	a.DELETE("", resetSettings(d))
}

func info(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		enabled, provider := d.Gif.Info()
		// the advertised endpoint names the version, so a client keeps using
		// the version it was built for even after a newer default appears
		g := gin.H{"enabled": enabled, "endpoint": "/" + httpx.APIVersion + Endpoint}
		if provider != "" {
			g["provider"] = provider
		}
		c.JSON(http.StatusOK, gin.H{
			"name": d.Cfg.ServerName,
			"gif":  g,
			"api":  gin.H{"version": httpx.APIVersion, "supported": httpx.SupportedAPIVersions},
		})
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
