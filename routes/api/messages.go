package api

import (
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/format"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/mentions"
	"deltaapp.net/server/internal/metrics"
	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/store"
	"deltaapp.net/server/internal/ws"
)

const messagesPerPage = 100

func addMessageRoutes(g *gin.RouterGroup, d *app.Deps) {
	g.GET("/:guildId/:channelId/messages", httpx.RateLimit(40), viaDM(listMessages(d), getDMMessages(d)))
	g.GET("/:guildId/:channelId/:messageId", httpx.RateLimit(10*60), getMessage(d))
	g.POST("/:guildId/:channelId/messages", httpx.RateLimit(300), viaDM(createMessage(d), postDMMessage(d)))
	g.DELETE("/:guildId/:channelId/messages/:messageId", httpx.RateLimit(30), viaDM(deleteMessage(d), deleteDMMessage(d)))
}

// viaDM serves "/channels/@me/:channelId/..." with the direct-message
// handler, so clients can use the same URL shape for guilds and DMs.
func viaDM(guild, dm gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Param("guildId") == "@me" {
			dm(c)
			return
		}
		guild(c)
	}
}

// canReadChannel checks guild membership plus channel membership or the
// PUBLIC permission.
func canReadChannel(d *app.Deps, c *gin.Context, user *model.User, guildID string, ch *model.Channel) (bool, error) {
	member, err := d.Store.IsGuildMember(c.Request.Context(), guildID, user.ID)
	if err != nil || !member {
		return false, err
	}
	return ch.HasMember(user.ID) || ch.IsPublic(), nil
}

// channelInGuild reports whether the channel really belongs to the guild in
// the URL, so a guild path can't be used to read another guild's channel.
func channelInGuild(ch *model.Channel, guildID string) bool {
	return ch != nil && ch.GuildID != nil && *ch.GuildID == guildID
}

// listMessages returns messages by page, or relative to a message with
// ?after=, ?before= or ?around=. Exactly one query parameter is allowed.
func listMessages(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		ctx := c.Request.Context()
		guildID, channelID := c.Param("guildId"), c.Param("channelId")

		// error if more than one query is provided
		if len(c.Request.URL.Query()) > 1 {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		page := intQuery(c, "page")
		after, before, around := c.Query("after"), c.Query("before"), c.Query("around")

		guild, err := d.Store.GuildByID(ctx, guildID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		channel, err := d.Store.ChannelByID(ctx, channelID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		// guild/channel do not exist, return bad request
		if guild == nil || !channelInGuild(channel, guildID) {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		ok, err := canReadChannel(d, c, user, guildID, channel)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		// not a member of the guild/channel, return 401 (Unauthorized)
		if !ok {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}

		totalPages := ceilDiv(channel.Messages, messagesPerPage)
		var msgs []model.Message

		switch {
		case page > 0:
			if page > totalPages {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
			msgs, err = d.Store.ChannelMessages(ctx, channelID, &guildID, messagesPerPage, (page-1)*messagesPerPage)
		case after != "":
			if !strings.HasPrefix(after, "m") {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
			msgs, err = d.Store.MessagesAfter(ctx, channelID, &guildID, after, messagesPerPage)
		case before != "":
			if !strings.HasPrefix(before, "m") {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
			msgs, err = d.Store.MessagesBefore(ctx, channelID, &guildID, before, messagesPerPage)
		case around != "":
			if !strings.HasPrefix(around, "m") {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
			// 50 | around | 50
			var older, newer []model.Message
			if older, err = d.Store.MessagesBefore(ctx, channelID, &guildID, around, messagesPerPage/2); err == nil {
				newer, err = d.Store.MessagesFrom(ctx, channelID, &guildID, around, messagesPerPage/2)
			}
			msgs = append(older, newer...)
		}
		if err != nil {
			httpx.ServerError(c, err)
			return
		}

		sort.SliceStable(msgs, func(i, j int) bool {
			if msgs[i].CreatedAt.Equal(msgs[j].CreatedAt) {
				return msgs[i].ID < msgs[j].ID
			}
			return msgs[i].CreatedAt.Before(msgs[j].CreatedAt)
		})

		resp := gin.H{
			// TODO: better pagination and page numbering
			"pages":    totalPages,
			"messages": format.Messages(msgs),
		}
		if page > 0 {
			resp["currentPage"] = page
		}
		c.JSON(http.StatusOK, resp)
	}
}

// getMessage returns one message to members of its guild.
func getMessage(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		guildID, channelID := c.Param("guildId"), c.Param("channelId")

		// TODO: check if the user has perms in the guild/channel to get the message
		msg, err := d.Store.MessageByID(ctx, &guildID, channelID, c.Param("messageId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		// If no message return "Not Found"
		if msg == nil || msg.GuildID == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}

		user := httpx.CurrentUser(c)
		member := false
		if user != nil {
			if member, err = d.Store.IsGuildMember(ctx, *msg.GuildID, user.ID); err != nil {
				httpx.ServerError(c, err)
				return
			}
		}
		if !member {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		c.JSON(http.StatusOK, format.MessageOf(msg))
	}
}

type createMessageBody struct {
	Content   *string       `json:"content"`
	Embeds    []model.Embed `json:"embeds"`
	Ephemeral bool          `json:"ephemeral"`
}

// buildMentions resolves <@...> mentions in content against the database and
// returns the rewritten content plus the id -> username map.
func buildMentions(d *app.Deps, c *gin.Context, content string) (string, map[string]string, error) {
	ctx := c.Request.Context()
	ids, names := mentions.Extract(content)

	byID, err := d.Store.UsersByIDs(ctx, ids)
	if err != nil {
		return "", nil, err
	}
	byName, err := d.Store.UsersByUsernames(ctx, names)
	if err != nil {
		return "", nil, err
	}

	resolved := make([]mentions.User, 0, len(byID)+len(byName))
	for _, u := range byID {
		resolved = append(resolved, mentions.User{ID: u.ID, Username: u.Username})
	}
	for _, u := range byName {
		resolved = append(resolved, mentions.User{ID: u.ID, Username: u.Username})
	}
	return strings.TrimSpace(mentions.Rewrite(content, resolved)), mentions.Map(resolved), nil
}

// createMessage posts a message and notifies the channel and mentioned users.
func createMessage(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		var body createMessageBody
		if err := c.ShouldBindJSON(&body); err != nil {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		content := ""
		if body.Content != nil {
			content = *body.Content
		}
		if content == "" && body.Embeds == nil {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}

		ctx := c.Request.Context()
		guildID, channelID := c.Param("guildId"), c.Param("channelId")

		// the user must be in the guild and able to use the channel
		inGuild, err := d.Store.IsGuildMember(ctx, guildID, user.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if !inGuild {
			httpx.Fail(c, http.StatusForbidden)
			return
		}
		channel, err := d.Store.ChannelByID(ctx, channelID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if !channelInGuild(channel, guildID) || !(channel.HasMember(user.ID) || channel.IsPublic()) {
			httpx.Fail(c, http.StatusForbidden)
			return
		}

		content, mentionMap, err := buildMentions(d, c, content)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if content == "" && body.Embeds == nil {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}

		msg, err := d.Store.CreateMessage(ctx, store.NewMessage{
			Content:   content,
			Embeds:    body.Embeds,
			Author:    user,
			ChannelID: channelID,
			GuildID:   &guildID,
			Ephemeral: body.Ephemeral,
			Mentions:  mentionMap,
		})
		if err != nil {
			httpx.ServerError(c, err)
			return
		}

		out := format.MessageOf(msg)
		c.JSON(http.StatusOK, out)

		// emit mention event to mentioned users (not the author)
		var targets []string
		for id := range mentionMap {
			if id != user.ID {
				targets = append(targets, id)
			}
		}
		if len(targets) > 0 {
			d.Hub.EmitMany(targets, ws.Event{Op: ws.OpMention, D: out})
		}
		d.Metrics.Inc(metrics.Messages, "event", "created")
		d.Hub.Emit(channelID, ws.Event{Op: ws.OpMessageCreate, D: out})
	}
}

// deleteMessage lets the author, the guild owner or staff delete a message.
func deleteMessage(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		ctx := c.Request.Context()
		guildID, channelID := c.Param("guildId"), c.Param("channelId")

		msg, err := d.Store.MessageByID(ctx, &guildID, channelID, c.Param("messageId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if msg == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}

		allowed := msg.Author.ID == user.ID || user.Roles&model.RoleStaff != 0
		if !allowed {
			// TODO: create and use permissions instead of just owner checking
			guild, err := d.Store.GuildByID(ctx, guildID)
			if err != nil {
				httpx.ServerError(c, err)
				return
			}
			allowed = guild != nil && guild.OwnerID == user.ID
		}
		if !allowed {
			httpx.Fail(c, http.StatusForbidden)
			return
		}

		if err := d.Store.DeleteMessage(ctx, msg); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusNoContent)

		d.Metrics.Inc(metrics.Messages, "event", "deleted")
		// tell clients to remove the message from the UI
		d.Hub.Emit(msg.ChannelID, ws.Event{Op: ws.OpMessageDelete, D: gin.H{"id": msg.ID}})
	}
}
