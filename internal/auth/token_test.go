package auth

import (
	"context"
	"strings"
	"testing"
	"time"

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

func TestLegacyTokenHasNoSession(t *testing.T) {
	m := testManager(t)
	tok, err := m.Generate("u1", "a@b")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := m.Parse(tok)
	if err != nil || claims.SessionID != "" {
		t.Fatalf("claims %+v err %v", claims, err)
	}
}

func TestRejectLegacy(t *testing.T) {
	m := testManager(t)
	user := &model.User{ID: "u1", Handle: "a@b"}
	legacy, _ := m.Generate("u1", "a@b")
	session, _ := m.GenerateAccess("u1", "a@b", "s1", time.Minute)

	open := &Service{Tokens: m, Users: fakeUsers{user}}
	if open.UserFromToken(context.Background(), legacy) == nil {
		t.Error("legacy token should work while legacy tokens are allowed")
	}

	strict := &Service{Tokens: m, Users: fakeUsers{user}, RejectLegacy: true}
	if strict.UserFromToken(context.Background(), legacy) != nil {
		t.Error("legacy token accepted with RejectLegacy")
	}
	u, claims := strict.Resolve(context.Background(), session)
	if u == nil || claims == nil || claims.SessionID != "s1" {
		t.Errorf("session token refused: %v %v", u, claims)
	}
}
