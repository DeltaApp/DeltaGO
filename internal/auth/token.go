// Package auth issues and verifies API tokens.
//
// Tokens are HS256 JWTs signed with a server secret (JWT_SECRET) and are
// always signature-verified. They carry only the user id and handle; unlike
// the original they never embed the password hash.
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

// Generate issues a token valid for one year.
func (m *Manager) Generate(userID, handle string) (string, error) {
	now := m.now()
	claims := Claims{
		UserID: userID,
		Handle: handle,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(tokenTTL)),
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
}

// UserFromToken returns the user a valid token belongs to, or nil.
func (s *Service) UserFromToken(ctx context.Context, token string) *model.User {
	claims, err := s.Tokens.Parse(token)
	if err != nil {
		return nil
	}
	user, err := s.Users.UserByID(ctx, claims.UserID)
	if err != nil {
		slog.Error("auth: loading user for token", "err", err)
		return nil
	}
	if user == nil || user.Handle != claims.Handle {
		return nil
	}
	return user
}

// ValidFor reports whether token is a currently valid token for user.
func (s *Service) ValidFor(token string, user *model.User) bool {
	claims, err := s.Tokens.Parse(token)
	return err == nil && claims.UserID == user.ID && claims.Handle == user.Handle
}
