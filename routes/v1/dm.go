package v1

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/format"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/store"
)

const dmMessagesPerPage = 30

// TODO: enable. Limit 0 keeps the direct-message routes switched off, exactly
// as in the original (its intended limits are in the comments).
func addDMRoutes(g *gin.RouterGroup, d *app.Deps) {
	g.GET("/:channelId", httpx.RateLimit(0), getDM(d))                   // 40
	g.GET("/:channelId/messages", httpx.RateLimit(0), getDMMessages(d))  // 60
	g.POST("/:channelId/messages", httpx.RateLimit(0), postDMMessage(d)) // 40
}

// loadDM resolves the DM channel and checks the caller is one of its
// parties. It writes the error response itself and returns ok=false then.
func loadDM(d *app.Deps, c *gin.Context) (*model.Channel, *model.User, bool) {
	user := httpx.CurrentUser(c)
	if user == nil {
		httpx.Fail(c, http.StatusUnauthorized)
		return nil, nil, false
	}
	channel, err := d.Store.ChannelByID(c.Request.Context(), c.Param("channelId"))
	if err != nil {
		httpx.ServerError(c, err)
		return nil, nil, false
	}
	// If channel does not exist (or is not a DM) return "Not Found"
	if channel == nil || channel.Type != model.ChannelDM {
		httpx.Fail(c, http.StatusNotFound)
		return nil, nil, false
	}
	// user is not one of the parties included in the dm channel
	if !channel.HasMember(user.ID) {
		httpx.Fail(c, http.StatusUnauthorized)
		return nil, nil, false
	}
	return channel, user, true
}

func getDM(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		channel, _, ok := loadDM(d, c)
		if !ok {
			return
		}
		c.JSON(http.StatusOK, format.ChannelOf(channel))
	}
}

func getDMMessages(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		channel, _, ok := loadDM(d, c)
		if !ok {
			return
		}
		page := intQuery(c, "page")
		if page == 0 {
			page = 1
		}

		msgs, err := d.Store.ChannelMessages(c.Request.Context(), channel.ID, nil, messagesPerPage, 0)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		// no messages, page 1 of 1
		if len(msgs) == 0 {
			c.JSON(http.StatusOK, gin.H{"currentPage": 1, "pages": 1, "messages": []format.Message{}})
			return
		}

		start := min((page-1)*dmMessagesPerPage, len(msgs))
		end := min(page*dmMessagesPerPage, len(msgs))
		c.JSON(http.StatusOK, gin.H{
			"currentPage": page,
			"pages":       ceilDiv(len(msgs), dmMessagesPerPage),
			"messages":    format.Messages(msgs[start:end]),
		})
	}
}

func postDMMessage(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		channel, user, ok := loadDM(d, c)
		if !ok {
			return
		}
		var body createMessageBody
		if err := c.ShouldBindJSON(&body); err != nil {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		content := ""
		if body.Content != nil {
			content = strings.TrimSpace(*body.Content)
		}
		if content == "" && body.Embeds == nil {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}

		msg, err := d.Store.CreateMessage(c.Request.Context(), store.NewMessage{
			Content:   content,
			Embeds:    body.Embeds,
			Author:    user,
			ChannelID: channel.ID,
			GuildID:   nil,
			Ephemeral: body.Ephemeral,
		})
		if err != nil {
			httpx.ServerError(c, err)
			return
		}

		out := format.MessageOf(msg)
		c.JSON(http.StatusOK, gin.H{
			"id":        out.ID,
			"content":   out.Content,
			"embeds":    out.Embeds,
			"system":    out.System,
			"author":    out.Author,
			"channelId": out.ChannelID,
			"hidden":    out.Ephemeral,
		})
	}
}
