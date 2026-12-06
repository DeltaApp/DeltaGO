package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"deltaapp.net/server/internal/model"
)

type fakeUsers struct{ u *model.User }

func (f fakeUsers) UserByID(context.Context, string) (*model.User, error) { return f.u, nil }

func testManager(t *testing.T) *Manager {
	t.Helper()
	m, err := NewManager(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAccessTokenCarriesSessionAndExpires(t *testing.T) {
	m := testManager(t)
	base := time.Now()
	m.now = func() time.Time { return base }

	tok, err := m.GenerateAccess("u1", "a@b", "s123", 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := m.Parse(tok)
	if err != nil {
		t.Fatal(err)
	}
	if claims.SessionID != "s123" || claims.UserID != "u1" || claims.Handle != "a@b" {
		t.Fatalf("unexpected claims %+v", claims)
	}
	if got := claims.ExpiresAt.Time.Sub(base); got != 10*time.Minute {
		t.Fatalf("lifetime %v, want 10m", got)
	}

	m.now = func() time.Time { return base.Add(11 * time.Minute) }
	if _, err := m.Parse(tok); err == nil {
		t.Fatal("expired access token accepted")
	}
}

func TestGenerateAccessNeedsSessionAndLifetime(t *testing.T) {
	m := testManager(t)
	if _, err := m.GenerateAccess("u1", "a@b", "", time.Minute); err == nil {
		t.Error("empty session id accepted")
	}
	if _, err := m.GenerateAccess("u1", "a@b", "s1", 0); err == nil {
		t.Error("zero lifetime accepted")
	}
}

func TestTokenWithoutSessionIsRefused(t *testing.T) {
	m := testManager(t)
	bare, err := jwt.NewWithClaims(jwt.SigningMethodHS256, Claims{
		UserID: "u1", Handle: "a@b",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: issuer, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}).SignedString(m.secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Parse(bare); err == nil {
		t.Fatal("a token without a session id was accepted")
	}
}

func TestResolveReturnsSession(t *testing.T) {
	m := testManager(t)
	user := &model.User{ID: "u1", Handle: "a@b"}
	tok, _ := m.GenerateAccess("u1", "a@b", "s1", time.Minute)
	svc := &Service{Tokens: m, Users: fakeUsers{user}}
	u, claims := svc.Resolve(context.Background(), tok)
	if u == nil || claims == nil || claims.SessionID != "s1" {
		t.Fatalf("session token refused: %v %v", u, claims)
	}
	other, _ := m.GenerateAccess("u1", "someone@else", "s1", time.Minute)
	if svc.UserFromToken(context.Background(), other) != nil {
		t.Error("token with a stale handle accepted")
	}
}
