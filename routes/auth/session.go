package auth

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
	iauth "deltaapp.net/server/internal/auth"
	"deltaapp.net/server/internal/config"
	"deltaapp.net/server/internal/httpx"
	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/store"
)

// How a client keeps its refresh token.
const (
	modeLegacy = ""       // no session: the old one-year token
	modeToken  = "token"  // refresh token in the response body (apps, backends)
	modeCookie = "cookie" // refresh token in an HttpOnly cookie (browsers)
)

// refreshGrace is how long the token that was just replaced is still accepted,
// so a retried request or a second tab is not taken for theft.
const refreshGrace = 10 * time.Second

// csrfHeader must be sent, with the value "1", on every request that relies on
// the refresh cookie. A cross-site page cannot add a custom header without a
// CORS preflight, and the preflight only succeeds for allowed origins.
const csrfHeader = "X-Delta-CSRF"

// parseMode validates the "session" field of login and register. It writes the
// error response itself and returns ok=false when the request must stop.
func parseMode(c *gin.Context, d *app.Deps, v string) (mode string, ok bool) {
	switch v {
	case modeLegacy:
		if !d.Cfg.AuthLegacyTokens {
			httpx.FailMsg(c, http.StatusBadRequest, `"session" must be "cookie" or "token"`)
			return "", false
		}
		return modeLegacy, true
	case modeToken:
		return modeToken, true
	case modeCookie:
		if len(d.Cfg.AuthAllowedOrigins) == 0 {
			httpx.FailMsg(c, http.StatusBadRequest, "Cookie sessions are not enabled on this server")
			return "", false
		}
		if !webRequestOK(c, d) {
			httpx.FailMsg(c, http.StatusForbidden, "Origin not allowed")
			return "", false
		}
		return modeCookie, true
	default:
		httpx.FailMsg(c, http.StatusBadRequest, `"session" must be "cookie" or "token"`)
		return "", false
	}
}

// webRequestOK is the CSRF check for anything that sets or uses the refresh
// cookie: the custom header must be present, and if the browser says which
// page the request comes from, that origin must be one of AUTH_ALLOWED_ORIGINS.
func webRequestOK(c *gin.Context, d *app.Deps) bool {
	if c.GetHeader(csrfHeader) != "1" {
		return false
	}
	origin := c.GetHeader("Origin")
	return origin == "" || iauth.OriginAllowed(d.Cfg.AuthAllowedOrigins, origin)
}

// startSession creates a session for user and answers with its tokens.
func startSession(c *gin.Context, d *app.Deps, user *model.User, mode string, status int, message string) {
	refresh, hash, err := iauth.NewRefreshToken()
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	id, err := iauth.NewSessionID()
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	sess := &store.Session{ID: id, UserID: user.ID, Mode: mode, UserAgent: clipUserAgent(c.Request.UserAgent())}
	if err := d.Store.CreateSession(c.Request.Context(), sess, hash, d.Cfg.AuthIdleTTL, d.Cfg.AuthMaxTTL); err != nil {
		httpx.ServerError(c, err)
		return
	}
	respondTokens(c, d, user, sess, refresh, status, message)
}

// respondTokens writes the access token and, when refresh is not empty, hands
// the refresh token to the client the way the session's mode says: in a cookie
// the page's scripts cannot read, or in the body.
func respondTokens(c *gin.Context, d *app.Deps, user *model.User, sess *store.Session, refresh string, status int, message string) {
	access, err := d.Tokens.GenerateAccess(user.ID, user.Handle, sess.ID, d.Cfg.AuthAccessTTL)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	body := gin.H{
		"accessToken": access,
		"tokenType":   "Bearer",
		"expiresIn":   int(d.Cfg.AuthAccessTTL.Seconds()),
		"sessionId":   sess.ID,
	}
	if message != "" {
		body["message"] = message
	}
	if refresh != "" {
		if sess.Mode == modeCookie {
			setRefreshCookie(c.Writer, d.Cfg, refresh, time.Until(sess.ExpiresAt))
		} else {
			body["refreshToken"] = refresh
		}
	}
	noStore(c)
	c.JSON(status, body)
}

func noStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
}

// presentedRefresh finds the refresh token of a request: the "refreshToken"
// field of the JSON body (token mode) or else the cookie (cookie mode).
func presentedRefresh(c *gin.Context, d *app.Deps) (token, mode string) {
	var body struct {
		RefreshToken string `json:"refreshToken"`
	}
	_ = c.ShouldBindJSON(&body) // the body is optional
	if body.RefreshToken != "" {
		return body.RefreshToken, modeToken
	}
	if ck, err := c.Request.Cookie(cookieName(d.Cfg)); err == nil && ck.Value != "" {
		return ck.Value, modeCookie
	}
	return "", ""
}

// rejectSession answers 401 and, for a browser session, removes the dead cookie.
func rejectSession(c *gin.Context, d *app.Deps, mode string) {
	if mode == modeCookie {
		clearRefreshCookie(c.Writer, d.Cfg)
	}
	noStore(c)
	httpx.FailMsg(c, http.StatusUnauthorized, "Invalid or expired session")
}

func refreshHandler(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer httpx.CountAuth(d.Metrics, c, "refresh")
		token, mode := presentedRefresh(c, d)
		if mode == modeCookie && !webRequestOK(c, d) {
			httpx.FailMsg(c, http.StatusForbidden, "Origin not allowed")
			return
		}
		hash, ok := iauth.HashRefreshToken(token)
		if !ok {
			rejectSession(c, d, mode)
			return
		}
		next, nextHash, err := iauth.NewRefreshToken()
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		sealed, err := iauth.SealRefresh(d.Cfg.JWTSecret, next)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		ctx := c.Request.Context()
		sess, outcome, err := d.Store.RotateRefresh(ctx, hash, nextHash, sealed, mode, d.Cfg.AuthIdleTTL, refreshGrace)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		switch outcome {
		case store.RotateOK, store.RotateGrace:
		case store.RotateReuse:
			slog.Warn("auth: refresh token reused, session revoked", "user", sess.UserID, "session", sess.ID)
			rejectSession(c, d, mode)
			return
		default:
			rejectSession(c, d, mode)
			return
		}

		user, err := d.Store.UserByID(ctx, sess.UserID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		if user == nil || user.Disabled || user.Deleted {
			if _, err := d.Store.RevokeSession(ctx, sess.UserID, sess.ID); err != nil {
				slog.Error("auth: revoking session of a disabled user", "err", err)
			}
			rejectSession(c, d, mode)
			return
		}
		// A retry within the grace period (the first answer was lost, or a second
		// tab asked at the same time) gets the very same refresh token again, so
		// whichever answer the client keeps, it holds the current token.
		refresh := next
		if outcome == store.RotateGrace {
			refresh, _ = iauth.OpenRefresh(d.Cfg.JWTSecret, sess.Sealed) // "" if it is gone: access token only
		}
		respondTokens(c, d, user, sess, refresh, http.StatusOK, "")
	}
}

func logoutHandler(d *app.Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer httpx.CountAuth(d.Metrics, c, "logout")
		token, mode := presentedRefresh(c, d)
		if mode == modeCookie && !webRequestOK(c, d) {
			httpx.FailMsg(c, http.StatusForbidden, "Origin not allowed")
			return
		}
		if hash, ok := iauth.HashRefreshToken(token); ok {
			if _, err := d.Store.RevokeSessionByRefresh(c.Request.Context(), hash); err != nil {
				httpx.ServerError(c, err)
				return
			}
		}
		if len(d.Cfg.AuthAllowedOrigins) > 0 {
			clearRefreshCookie(c.Writer, d.Cfg)
		}
		noStore(c)
		c.Status(http.StatusNoContent)
	}
}

// clipUserAgent keeps the label of a session short and valid UTF-8.
func clipUserAgent(ua string) string {
	ua = strings.ToValidUTF8(ua, "")
	if r := []rune(ua); len(r) > 200 {
		ua = string(r[:200])
	}
	return ua
}

// The refresh cookie. HttpOnly keeps it from scripts (so a cross-site-scripting
// bug cannot steal it), Secure and the __Secure- prefix keep it off plain
// http, SameSite keeps other sites from sending it, and Path limits it to the
// auth routes so it is not sent along with every API call.
func cookieName(cfg *config.Config) string {
	if cfg.AuthCookieSecure {
		return "__Secure-delta_rt"
	}
	return "delta_rt"
}

func sameSite(v string) http.SameSite {
	switch v {
	case "lax":
		return http.SameSiteLaxMode
	case "none":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteStrictMode
	}
}

func setRefreshCookie(w http.ResponseWriter, cfg *config.Config, token string, life time.Duration) {
	maxAge := int(life.Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName(cfg), Value: token, Path: cfg.AuthCookiePath, MaxAge: maxAge,
		HttpOnly: true, Secure: cfg.AuthCookieSecure, SameSite: sameSite(cfg.AuthCookieSameSite),
	})
}

func clearRefreshCookie(w http.ResponseWriter, cfg *config.Config) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName(cfg), Value: "", Path: cfg.AuthCookiePath, MaxAge: -1,
		HttpOnly: true, Secure: cfg.AuthCookieSecure, SameSite: sameSite(cfg.AuthCookieSameSite),
	})
}
