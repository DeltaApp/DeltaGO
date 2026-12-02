package api

import (
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/format"
	"deltaapp.net/server/internal/httpx"
)

const channelsPerPage = 30

func addGuildRoutes(g *gin.RouterGroup, d *app.Deps) {
	g.GET("/:guildId", httpx.RateLimit(40), getGuild(d))
	g.GET("/:guildId/channels", httpx.RateLimit(40), getGuildChannels(d))

	// Members.
	g.GET("/:guildId/members", httpx.RateLimit(20), getMembers(d))
	g.POST("/:guildId/members", httpx.RateLimit(20), joinGuild(d))
	g.DELETE("/:guildId/members", httpx.RateLimit(30), leaveGuild(d))

	g.POST("", httpx.RateLimit(5), createGuild(d))
	g.DELETE("/:guildId", httpx.RateLimit(5), deleteGuild(d))
}

// getGuild returns public info to everyone and full data to members.
func getGuild(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		guild, err := d.Store.GuildByID(ctx, c.Param("guildId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if guild == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}

		member := false
		if user := httpx.CurrentUser(c); user != nil {
			if member, err = d.Store.IsGuildMember(ctx, guild.ID, user.ID); err != nil {
				httpx.ServerError(c, err)
				return
			}
		}
		// Not a member (or not logged in): some public info only.
		if !member {
			c.JSON(http.StatusOK, format.PublicGuildOf(guild))
			return
		}

		full, err := d.Store.GuildFull(ctx, guild.ID)
		if err != nil || full == nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, format.GuildOf(full))
	}
}

// getGuildChannels lists a guild's channels, 30 per page, for members.
func getGuildChannels(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		ctx := c.Request.Context()
		guildID := c.Param("guildId")

		page := intQuery(c, "page")
		if page == 0 {
			page = 1
		}

		guild, err := d.Store.GuildByID(ctx, guildID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		// invalid guildId or guild does not exist, return bad request
		if guild == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		member, err := d.Store.IsGuildMember(ctx, guildID, user.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		// not a member of the guild, return 401 (Unauthorized)
		if !member {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}

		channels, err := d.Store.GuildChannels(ctx, guildID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		// No channels, return internal error
		if len(channels) == 0 {
			httpx.Fail(c, http.StatusInternalServerError)
			return
		}

		start := min((page-1)*channelsPerPage, len(channels))
		end := min(page*channelsPerPage, len(channels))
		c.JSON(http.StatusOK, gin.H{
			"currentPage": page,
			"pages":       ceilDiv(len(channels), channelsPerPage),
			"channels":    format.Channels(channels[start:end]),
		})
	}
}

// getMembers lists a guild's members.
func getMembers(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		ctx := c.Request.Context()
		guild, err := d.Store.GuildByID(ctx, c.Param("guildId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if guild == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}

		// TODO: implement permissions system
		ids, err := d.Store.GuildMemberIDs(ctx, guild.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		members, err := d.Store.UsersByIDs(ctx, ids)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"members": format.PublicUsers(members)})
	}
}

// joinGuild adds the current user to the guild.
func joinGuild(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		ctx := c.Request.Context()
		guild, err := d.Store.GuildByID(ctx, c.Param("guildId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if guild == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		if err := d.Store.AddGuildMember(ctx, guild.ID, user.ID); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusAccepted)
	}
}

// leaveGuild removes the caller from the guild. The owner cannot leave: the
// guild would have nobody in charge, so the owner deletes it instead.
func leaveGuild(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		ctx := c.Request.Context()
		guild, err := d.Store.GuildByID(ctx, c.Param("guildId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if guild == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		if guild.OwnerID == user.ID {
			httpx.FailMsg(c, http.StatusConflict, "The owner cannot leave the guild; delete it instead")
			return
		}
		was, err := d.Store.RemoveGuildMember(ctx, guild.ID, user.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if !was {
			httpx.Fail(c, http.StatusNotFound) // not a member
			return
		}
		c.Status(http.StatusNoContent)
	}
}

const (
	maxGuildNameLen   = 40
	maxOwnedGuilds    = 10
	maxImageURLLength = 512
)

type createGuildBody struct {
	Name string  `json:"name"`
	Icon *string `json:"icon"`
}

// validImageURL accepts an absolute http(s) URL of reasonable length.
func validImageURL(s string) bool {
	if len(s) == 0 || len(s) > maxImageURLLength {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// createGuild creates a guild owned by the caller, with a public #general channel.
func createGuild(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		var body createGuildBody
		if err := c.ShouldBindJSON(&body); err != nil {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		name := strings.TrimSpace(body.Name)
		if n := utf8.RuneCountInString(name); n < 1 || n > maxGuildNameLen ||
			(body.Icon != nil && !validImageURL(*body.Icon)) {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		ctx := c.Request.Context()
		owned, err := d.Store.CountOwnedGuilds(ctx, user.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if owned >= maxOwnedGuilds {
			httpx.FailMsg(c, http.StatusConflict, "Too many guilds")
			return
		}
		guild, err := d.Store.CreateGuild(ctx, name, body.Icon, user.ID)
		if err != nil || guild == nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusCreated, format.GuildOf(guild))
	}
}

// deleteGuild soft-deletes a guild; only its owner may do so.
func deleteGuild(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		ctx := c.Request.Context()
		guild, err := d.Store.GuildByID(ctx, c.Param("guildId"))
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if guild == nil {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		if guild.OwnerID != user.ID {
			httpx.Fail(c, http.StatusForbidden)
			return
		}
		if err := d.Store.MarkGuildDeleted(ctx, guild.ID); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}
