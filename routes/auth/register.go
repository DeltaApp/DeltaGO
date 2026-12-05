package auth

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/snowflake"
	"deltaapp.net/server/internal/store"
)

const (
	bcryptCost          = 10
	defaultHandleDomain = "deltaapp.net"
)

type registerBody struct {
	Username string `json:"username"`
	Handle   string `json:"handle"`
	Password string `json:"password"`
	// Session is "cookie" or "token" for a short-lived session, or empty for
	// the legacy one-year token.
	Session string `json:"session"`
}

func registerHandler(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer httpx.CountAuth(d.Metrics, c, "register")
		var body registerBody
		if err := c.ShouldBindJSON(&body); err != nil || body.Username == "" || body.Password == "" {
			httpx.FailMsg(c, http.StatusBadRequest, "Invalid credentials")
			return
		}
		mode, ok := parseMode(c, d, body.Session)
		if !ok {
			return
		}
		ctx := c.Request.Context()

		username := strings.ToLower(body.Username)
		if !model.ValidUsername(username) {
			httpx.FailMsg(c, http.StatusBadRequest, "Invalid username.")
			return
		}

		// default handle
		handle := body.Handle
		if handle == "" {
			handle = username + "@" + defaultHandleDomain
		}

		existing, err := d.Store.UserByUsernameOrHandle(ctx, username, handle)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if existing != nil {
			httpx.FailMsg(c, http.StatusConflict, "Username or handle taken.")
			return
		}

		hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcryptCost)
		if err != nil {
			if errors.Is(err, bcrypt.ErrPasswordTooLong) {
				httpx.FailMsg(c, http.StatusBadRequest, "Password too long.")
				return
			}
			httpx.ServerError(c, err)
			return
		}

		id := snowflake.New('u')
		token := "" // sessions keep no long-lived token on the user
		if mode == modeLegacy {
			token, err = d.Tokens.Generate(id, handle)
			if err != nil {
				httpx.ServerError(c, err)
				return
			}
		}

		user := &model.User{
			ID:       id,
			Username: username,
			Handle:   handle,
			Avatar:   model.DefaultAvatar(d.Cfg.APIOrigin, id),
			Password: string(hash),
			Token:    token,
		}
		if err := d.Store.CreateUser(ctx, user, d.Cfg.DefaultGuildID); err != nil {
			if errors.Is(err, store.ErrConflict) {
				httpx.FailMsg(c, http.StatusConflict, "Username or handle taken.")
				return
			}
			httpx.ServerError(c, err)
			return
		}

		if mode != modeLegacy {
			startSession(c, d, user, mode, http.StatusCreated, "Registered successfully")
			return
		}
		c.JSON(http.StatusCreated, gin.H{"token": token, "message": "Registered successfully"})
	}
}
