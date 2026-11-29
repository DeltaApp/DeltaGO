package v1

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/format"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/model"
)

func addUserRoutes(g *gin.RouterGroup, d *app.Deps) {
	g.GET("/:userId", httpx.RateLimit(60), getUser(d))
	g.PATCH("/@me", httpx.RateLimit(20), patchMe(d))
	g.DELETE("/:userId", httpx.RateLimit(5), deleteUser(d)) // destructive, keep it tight
}

// getUser returns a user by id, or the current user (with private data) for "@me".
func getUser(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		id := c.Param("userId")

		if id == "@me" {
			me := httpx.CurrentUser(c)
			// no authenticated "me", return bad request
			if me == nil {
				httpx.Fail(c, http.StatusBadRequest)
				return
			}
			guilds, err := d.Store.GuildsForUser(ctx, me.ID)
			if err != nil {
				httpx.ServerError(c, err)
				return
			}
			// public user data + protected private info
			c.JSON(http.StatusOK, format.MeUser(me, guilds))
			return
		}

		user, err := d.Store.UserByID(ctx, id)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		// a deleted user looks exactly like one that never existed
		if user == nil || user.Deleted {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		c.JSON(http.StatusOK, format.PublicUser(user))
	}
}

// patchMe is a placeholder, as in the original.
func patchMe(_ *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if httpx.CurrentUser(c) == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		// TODO: handle editing the user & return the new user
		c.JSON(http.StatusOK, gin.H{})
	}
}

// deleteUser lets staff soft-delete another (non-staff) user's account.
func deleteUser(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := httpx.CurrentUser(c)
		if user == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		// only staff may delete accounts through this route
		if user.Roles&model.RoleStaff == 0 {
			httpx.Fail(c, http.StatusForbidden)
			return
		}

		userID := c.Param("userId")
		// "@me" is not a target here, and staff can't remove their own account from this route
		if userID == "@me" || userID == user.ID {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}

		ctx := c.Request.Context()
		target, err := d.Store.UserByID(ctx, userID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if target == nil || target.Deleted {
			httpx.Fail(c, http.StatusNotFound)
			return
		}
		// never allow deleting another staff account from the API
		if target.Roles&model.RoleStaff != 0 {
			httpx.Fail(c, http.StatusForbidden)
			return
		}

		// soft delete: keep the row so existing messages still resolve their author,
		// but make the account unusable, to be actually deleted later
		// TODO: also invalidate this user's tokens and sessions here, and
		// disconnect their websocket connections.
		if err := d.Store.SoftDeleteUser(ctx, target.ID); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}
