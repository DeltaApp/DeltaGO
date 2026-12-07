package api

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/httpx"
)

const maxModerationUpload = 12 << 20

func addModerationRoutes(g *gin.RouterGroup, d *app.Deps) {
	g.POST("/moderation/scan", httpx.RateLimit(10), scanImage(d))
}

// scanImage scans a caller-uploaded image. It does not fetch remote URLs or
// persist media; clients should only attach/store media after an "allow" result.
func scanImage(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if httpx.CurrentUser(c) == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		if d.NSFW == nil || !d.NSFW.Enabled() {
			httpx.FailMsg(c, http.StatusServiceUnavailable, "Image moderation is not configured")
			return
		}

		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxModerationUpload+(1<<20))
		if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				httpx.FailMsg(c, http.StatusRequestEntityTooLarge, "Image upload is too large")
			} else {
				httpx.FailMsg(c, http.StatusBadRequest, "Expected multipart form with an image file")
			}
			return
		}
		if c.Request.MultipartForm != nil {
			defer c.Request.MultipartForm.RemoveAll()
		}
		file, header, err := c.Request.FormFile("file")
		if err != nil {
			httpx.FailMsg(c, http.StatusBadRequest, "Missing multipart file field 'file'")
			return
		}
		defer file.Close()
		if header.Size > maxModerationUpload {
			httpx.FailMsg(c, http.StatusRequestEntityTooLarge, "Image exceeds the 12 MiB limit")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(file, maxModerationUpload+1))
		if err != nil {
			httpx.FailMsg(c, http.StatusBadRequest, "Could not read uploaded image")
			return
		}
		if len(raw) == 0 {
			httpx.FailMsg(c, http.StatusBadRequest, "Empty image")
			return
		}
		if len(raw) > maxModerationUpload {
			httpx.FailMsg(c, http.StatusRequestEntityTooLarge, "Image exceeds the 12 MiB limit")
			return
		}
		contentType := http.DetectContentType(raw)
		if !strings.HasPrefix(contentType, "image/") {
			httpx.FailMsg(c, http.StatusUnsupportedMediaType, "Upload must contain an image")
			return
		}

		result, err := d.NSFW.Scan(c.Request.Context(), header.Filename, contentType, raw)
		if err != nil {
			// Fail closed: the API never reports an unscanned image as safe.
			httpx.FailMsg(c, http.StatusServiceUnavailable, "Image scanner unavailable or unable to process image")
			return
		}
		c.JSON(http.StatusOK, result)
	}
}
