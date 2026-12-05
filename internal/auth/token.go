// Package auth issues and verifies API tokens.
//
// Access tokens are HS256 JWTs signed with a server secret (JWT_SECRET) and
// are always signature-verified. They carry only the user id, the handle and
// (for session tokens) the session id, never the password hash. Session
// access tokens live for minutes and are renewed with an opaque refresh token
// (see refresh.go). Tokens without a session id are the legacy one-year kind.
package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"deltaapp.net/server/internal/model"
)

const (
	issuer   = "Delta"
	tokenTTL = 365 * 24 * time.Hour
)

// Claims is the JWT payload.
type Claims struct {
	UserID string `json:"userId"`
	Handle string `json:"handle"`
	// SessionID is set on short-lived session tokens and empty on legacy ones.
	SessionID string `json:"sid,omitempty"`
	jwt.RegisteredClaims
}

// Manager signs and parses tokens.
type Manager struct {
	secret []byte
	now    func() time.Time
}

// NewManager creates a Manager. The secret must be at least 32 bytes.
func NewManager(secret string) (*Manager, error) {
	if len(secret) < 32 {
		return nil, errors.New("auth: JWT secret must be at least 32 bytes")
	}
	return &Manager{secret: []byte(secret), now: time.Now}, nil
}

// Generate issues a legacy token valid for one year.
func (m *Manager) Generate(userID, handle string) (string, error) {
	return m.sign(userID, handle, "", tokenTTL)
}

// GenerateAccess issues a short-lived access token that belongs to a session.
func (m *Manager) GenerateAccess(userID, handle, sessionID string, ttl time.Duration) (string, error) {
	if sessionID == "" || ttl <= 0 {
		return "", errors.New("auth: access token needs a session id and a positive lifetime")
	}
	return m.sign(userID, handle, sessionID, ttl)
}

func (m *Manager) sign(userID, handle, sessionID string, ttl time.Duration) (string, error) {
	now := m.now()
	claims := Claims{
		UserID:    userID,
		Handle:    handle,
		SessionID: sessionID,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(m.secret)
}

// Parse verifies the signature, algorithm, issuer and expiry of a token.
func (m *Manager) Parse(token string) (*Claims, error) {
	claims := &Claims{}
	parsed, err := jwt.ParseWithClaims(token, claims,
		func(*jwt.Token) (any, error) { return m.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(m.now),
	)
	if err != nil {
		return nil, fmt.Errorf("auth: invalid token: %w", err)
	}
	if !parsed.Valid || claims.UserID == "" {
		return nil, errors.New("auth: invalid token")
	}
	return claims, nil
}

// UserStore is the part of the store the auth service needs.
type UserStore interface {
	UserByID(ctx context.Context, id string) (*model.User, error)
}

// Service resolves tokens to users.
type Service struct {
	Tokens *Manager
	Users  UserStore
	// RejectLegacy refuses the one-year tokens that carry no session id, so
	// every client has to use sessions (AUTH_LEGACY_TOKENS=false).
	RejectLegacy bool
}

// UserFromToken returns the user a valid token belongs to, or nil.
func (s *Service) UserFromToken(ctx context.Context, token string) *model.User {
	user, _ := s.Resolve(ctx, token)
	return user
}

// Resolve is UserFromToken that also returns the token's claims, so callers
// can tell which session a request belongs to. Both are nil for a bad token.
func (s *Service) Resolve(ctx context.Context, token string) (*model.User, *Claims) {
	claims, err := s.Tokens.Parse(token)
	if err != nil {
		return nil, nil
	}
	if claims.SessionID == "" && s.RejectLegacy {
		return nil, nil
	}
	user, err := s.Users.UserByID(ctx, claims.UserID)
	if err != nil {
		slog.Error("auth: loading user for token", "err", err)
		return nil, nil
	}
	if user == nil || user.Handle != claims.Handle {
		return nil, nil
	}
	return user, claims
}

// ValidFor reports whether token is a currently valid token for user.
func (s *Service) ValidFor(token string, user *model.User) bool {
	claims, err := s.Tokens.Parse(token)
	return err == nil && claims.UserID == user.ID && claims.Handle == user.Handle
}
