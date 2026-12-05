package auth

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"

	"deltaapp.net/server/internal/app"
	"deltaapp.net/server/internal/httpx"
)

type loginBody struct {
	Username string `json:"username"`
	Handle   string `json:"handle"`
	Password string `json:"password"`
	// Session is "cookie" or "token" for a short-lived session, or empty for
	// the legacy one-year token.
	Session string `json:"session"`
}

func loginHandler(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer httpx.CountAuth(d.Metrics, c, "login")
		var body loginBody
		if err := c.ShouldBindJSON(&body); err != nil ||
			(body.Username == "" && body.Handle == "") || body.Password == "" {
			httpx.FailMsg(c, http.StatusBadRequest, "Invalid credentials")
			return
		}
		mode, ok := parseMode(c, d, body.Session)
		if !ok {
			return
		}
		ctx := c.Request.Context()

		user, err := d.Store.UserByUsernameOrHandle(ctx, body.Username, body.Handle)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}

		if user == nil {
			httpx.FailMsg(c, http.StatusUnauthorized, "Invalid username or handle")
			return
		}

		if user.Deleted || user.Disabled {
			httpx.FailMsg(c, http.StatusUnauthorized, "Account is disabled or deleted")
			return
		}

		if bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(body.Password)) != nil {
			httpx.FailMsg(c, http.StatusUnauthorized, "Invalid password")
			return
		}

		if mode != modeLegacy {
			startSession(c, d, user, mode, http.StatusOK, "Logged in successfully")
			return
		}

		// Reuse the stored token while it is still valid, otherwise issue a new one.
		token := user.Token
		if token == "" || !d.Auth.ValidFor(token, user) {
			token, err = d.Tokens.Generate(user.ID, user.Handle)
			if err != nil {
				httpx.ServerError(c, err)
				return
			}
			if err := d.Store.SetUserToken(ctx, user.ID, token); err != nil {
				httpx.ServerError(c, err)
				return
			}
		}

		c.JSON(http.StatusOK, gin.H{"token": token, "message": "Logged in successfully"})
	}
}
