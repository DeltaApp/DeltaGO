package v1

import (
	"net/http"
	"strings"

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
	// TODO: enable (limit 0 keeps these routes switched off, as in the original)
	g.DELETE("/:guildId/members", httpx.RateLimit(0), leaveGuild(d)) // 30

	// Guild create/delete exist in the original source but were never mounted
	// and are rate-limited to 0; kept switched off the same way.
	g.POST("", httpx.RateLimit(0), createGuild(d))            // 5
	g.DELETE("/:guildId", httpx.RateLimit(0), deleteGuild(d)) // 5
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
		// If guild does not exist return "Bad Request"
		if guild == nil {
			httpx.Fail(c, http.StatusBadRequest)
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
			httpx.Fail(c, http.StatusBadRequest)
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
			httpx.Fail(c, http.StatusBadRequest)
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
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		if err := d.Store.AddGuildMember(ctx, guild.ID, user.ID); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusAccepted)
	}
}

// leaveGuild removes the current user from the guild.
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
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		// TODO: implement a permissions system (the original also read a
		// memberId from the body but always removed the caller).
		if err := d.Store.RemoveGuildMember(ctx, guild.ID, user.ID); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusOK)
	}
}

type createGuildBody struct {
	Name string  `json:"name"`
	Icon *string `json:"icon"`
}

// createGuild creates a guild owned by the caller.
func createGuild(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		var body createGuildBody
		if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.Name) == "" {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		guild, err := d.Store.CreateGuild(c.Request.Context(), strings.TrimSpace(body.Name), body.Icon, user.ID)
		if err != nil || guild == nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, format.GuildOf(guild))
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
		if guild == nil || guild.OwnerID != user.ID {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		// TODO: make it delete automatically after 14 days or alert an admin for deletion.
		if err := d.Store.MarkGuildDeleted(ctx, guild.ID); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusAccepted)
	}
}
