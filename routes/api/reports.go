package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/e2ee"
	"deltaapp.net/server/internal/format"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/store"
)

var (
	reportCategories = []string{"spam", "harassment", "hate", "sexual", "violence", "illegal", "other"}
	reportStatuses   = []string{"open", "actioned", "dismissed"}
)

const (
	maxReasonLen  = 500
	maxContextLen = 2000
	maxNoteLen    = 1000
)

// addReportRoutes registers message reporting for users and the staff queue.
// Staff cannot read end-to-end encrypted messages; the only way they see one
// is when a participant reports it and hands over the plaintext, which the
// server checks against the sender's franking commitment first.
func addReportRoutes(g *gin.RouterGroup, d *app.Deps) {
	g.POST("/reports", httpx.RateLimit(10), createReport(d))

	a := g.Group("/admin/reports", httpx.RateLimit(60), httpx.RequireStaff)
	a.GET("", listReports(d))
	a.GET("/:reportId", getReport(d))
	a.PATCH("/:reportId", patchReport(d))
}

type reportBody struct {
	ChannelID   string `json:"channelId"`
	MessageID   string `json:"messageId"`
	Category    string `json:"category"`
	Reason      string `json:"reason"`
	Context     string `json:"context"`
	Plaintext   string `json:"plaintext"`   // encrypted messages only (base64)
	FrankingKey string `json:"frankingKey"` // encrypted messages only (base64, 32 bytes)
}

func createReport(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		var b reportBody
		if err := c.ShouldBindJSON(&b); err != nil || b.ChannelID == "" || b.MessageID == "" ||
			!contains(reportCategories, b.Category) || len(b.Reason) > maxReasonLen || len(b.Context) > maxContextLen {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		ctx := c.Request.Context()
		channel, err := d.Store.ChannelByID(ctx, b.ChannelID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if channel == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		// the reporter must be able to see the channel
		var allowed bool
		if channel.GuildID == nil {
			allowed = channel.HasMember(user.ID)
		} else if allowed, err = canReadChannel(d, c, user, *channel.GuildID, channel); err != nil {
			httpx.ServerError(c, err)
			return
		}
		if !allowed {
			httpx.Fail(c, http.StatusForbidden)
			return
		}
		ev, err := d.Store.MessageForReport(ctx, channel.ID, b.MessageID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if ev == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		msg := ev.Message
		if msg.Author == nil || msg.Author.ID == user.ID {
			httpx.FailMsg(c, http.StatusBadRequest, "You cannot report your own message")
			return
		}

		in := store.NewReport{
			MessageID: msg.ID, ChannelID: channel.ID, GuildID: channel.GuildID,
			ReporterID: user.ID, AccusedID: msg.Author.ID, Category: b.Category,
			Reason: b.Reason, Context: b.Context, Encrypted: msg.Encrypted, Verified: true,
		}
		if msg.Encrypted {
			plain, err1 := e2ee.DecodeB64(b.Plaintext, e2ee.MaxEvidenceBytes)
			key, err2 := e2ee.DecodeB64(b.FrankingKey, e2ee.FrankingKeyBytes)
			if err1 != nil || err2 != nil || len(key) != e2ee.FrankingKeyBytes {
				httpx.FailMsg(c, http.StatusBadRequest, "plaintext and frankingKey are required for encrypted messages")
				return
			}
			if !d.Franker.Verify(plain, key, ev.Commitment, msg.FrankingTag, msg.ID, channel.ID, msg.Author.ID) {
				httpx.FailMsg(c, http.StatusUnprocessableEntity, "Franking verification failed")
				return
			}
			in.Evidence = plain
		} else {
			in.Evidence = []byte(msg.Content)
		}

		id, err := d.Store.CreateReport(ctx, in)
		switch {
		case err == store.ErrConflict:
			httpx.FailMsg(c, http.StatusConflict, "Already reported")
		case err != nil:
			httpx.ServerError(c, err)
		default:
			c.JSON(http.StatusCreated, gin.H{"id": id})
		}
	}
}

func reportView(r *store.Report) gin.H {
	h := gin.H{
		"id": r.ID, "messageId": r.MessageID, "channelId": r.ChannelID, "guildId": r.GuildID,
		"reporter": format.PublicUser(&r.Reporter), "accused": format.PublicUser(&r.Accused),
		"category": r.Category, "reason": r.Reason, "context": r.Context,
		"encrypted": r.Encrypted, "verified": r.Verified,
		"evidence": strings.ToValidUTF8(string(r.Evidence), "�"),
		"status":   r.Status, "note": r.Note, "createdAt": r.CreatedAt,
	}
	if r.ResolvedBy != nil {
		h["resolvedBy"] = *r.ResolvedBy
	}
	if r.ResolvedAt != nil {
		h["resolvedAt"] = *r.ResolvedAt
	}
	return h
}

func listReports(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		status := c.Query("status")
		if status != "" && !contains(reportStatuses, status) {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		limit := 25
		if v := c.Query("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 100 {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
			limit = n
		}
		page := max(intQuery(c, "page"), 1)
		list, total, err := d.Store.ListReports(c.Request.Context(), status, limit, (page-1)*limit)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		out := make([]gin.H, 0, len(list))
		for i := range list {
			out = append(out, reportView(&list[i]))
		}
		c.JSON(http.StatusOK, gin.H{"reports": out, "total": total, "currentPage": page, "pages": max(ceilDiv(total, limit), 1)})
	}
}

func getReport(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		r, err := d.Store.ReportByID(c.Request.Context(), c.Param("reportId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if r == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		c.JSON(http.StatusOK, reportView(r))
	}
}

func patchReport(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		staff := httpx.CurrentUser(c)
		var b struct {
			Status string  `json:"status"`
			Note   *string `json:"note"`
		}
		if err := c.ShouldBindJSON(&b); err != nil || !contains(reportStatuses, b.Status) ||
			(b.Note != nil && len(*b.Note) > maxNoteLen) {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		ctx := c.Request.Context()
		r, err := d.Store.ReportByID(ctx, c.Param("reportId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if r == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		note := r.Note
		if b.Note != nil {
			note = *b.Note
		}
		if _, err := d.Store.ResolveReport(ctx, r.ID, b.Status, note, staff.ID); err != nil {
			httpx.ServerError(c, err)
			return
		}
		r, err = d.Store.ReportByID(ctx, r.ID)
		if err != nil || r == nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, reportView(r))
	}
}

var _ = model.RoleStaff
