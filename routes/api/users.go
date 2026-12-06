package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/format"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/store"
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

// patchMe changes the caller's username and/or avatar and returns the updated
// private user. Fields that are absent are left alone.
func patchMe(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		me := httpx.CurrentUser(c)
		if me == nil {
			httpx.Fail(c, http.StatusUnauthorized)
			return
		}
		var raw map[string]json.RawMessage
		if err := c.ShouldBindJSON(&raw); err != nil || len(raw) == 0 {
			httpx.Fail(c, http.StatusBadRequest)
			return
		}
		var username, avatar *string
		for k, v := range raw {
			switch k {
			case "username":
				var s string
				if json.Unmarshal(v, &s) != nil {
					httpx.Fail(c, http.StatusBadRequest)
					return
				}
				s = strings.ToLower(s)
				if !model.ValidUsername(s) {
					httpx.FailMsg(c, http.StatusBadRequest, "Invalid username.")
					return
				}
				username = &s
			case "avatar":
				var s *string
				if json.Unmarshal(v, &s) != nil || (s != nil && *s != "" && !validImageURL(*s)) {
					httpx.Fail(c, http.StatusBadRequest)
					return
				}
				def := model.DefaultAvatar(d.Cfg.APIOrigin, me.ID)
				if s != nil && *s != "" {
					def = *s
				}
				avatar = &def
			default:
				httpx.FailMsg(c, http.StatusBadRequest, "Unknown field "+k)
				return
			}
		}
		ctx := c.Request.Context()
		if err := d.Store.UpdateUserProfile(ctx, me.ID, username, avatar); err != nil {
			if errors.Is(err, store.ErrConflict) {
				httpx.FailMsg(c, http.StatusConflict, "Username taken.")
				return
			}
			httpx.ServerError(c, err)
			return
		}
		updated, err := d.Store.UserByID(ctx, me.ID)
		if err != nil || updated == nil {
			httpx.ServerError(c, err)
			return
		}
		guilds, err := d.Store.GuildsForUser(ctx, me.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.JSON(http.StatusOK, format.MeUser(updated, guilds))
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
		// but make the account unusable, to be actually deleted later. The store
		// revokes its sessions; access tokens stop working at once because
		// Authenticate refuses deleted users. Open websockets are not closed.
		if err := d.Store.SoftDeleteUser(ctx, target.ID); err != nil {
			httpx.ServerError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}
