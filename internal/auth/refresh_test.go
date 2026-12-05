package auth

import (
	"bytes"
	"strings"
	"testing"
)

func TestRefreshTokenRoundTrip(t *testing.T) {
	tok, hash, err := NewRefreshToken()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok, "dr1_") || len(tok) != refreshLen {
		t.Fatalf("unexpected token shape %q", tok)
	}
	got, ok := HashRefreshToken(tok)
	if !ok || !bytes.Equal(got, hash) {
		t.Fatal("HashRefreshToken must give the hash NewRefreshToken returned")
	}
	if len(hash) != 32 {
		t.Fatalf("hash length %d, want 32", len(hash))
	}
}

func TestRefreshTokensAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		tok, _, err := NewRefreshToken()
		if err != nil {
			t.Fatal(err)
		}
		if seen[tok] {
			t.Fatal("duplicate refresh token")
		}
		seen[tok] = true
	}
}

func TestHashRefreshTokenRejectsJunk(t *testing.T) {
	tok, _, _ := NewRefreshToken()
	for _, bad := range []string{
		"", "dr1_", "x", tok[:len(tok)-1], tok + "a", "xx1_" + tok[4:],
		"eyJhbGciOiJIUzI1NiJ9.e30.abc", // a JWT is never a refresh token
	} {
		if _, ok := HashRefreshToken(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSessionID(t *testing.T) {
	a, err := NewSessionID()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewSessionID()
	if a == b || len(a) != 33 || a[0] != 's' {
		t.Fatalf("bad session ids %q %q", a, b)
	}
}

func TestSealOpenRefresh(t *testing.T) {
	secret := strings.Repeat("s", 32)
	tok, _, _ := NewRefreshToken()
	sealed, err := SealRefresh(secret, tok)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(tok)) {
		t.Fatal("sealed data contains the token in clear")
	}
	got, ok := OpenRefresh(secret, sealed)
	if !ok || got != tok {
		t.Fatalf("round trip failed: %q %v", got, ok)
	}
	again, _ := SealRefresh(secret, tok)
	if bytes.Equal(sealed, again) {
		t.Fatal("nonce must differ between seals")
	}
}

func TestOpenRefreshRejects(t *testing.T) {
	secret := strings.Repeat("s", 32)
	tok, _, _ := NewRefreshToken()
	sealed, _ := SealRefresh(secret, tok)

	if _, ok := OpenRefresh(strings.Repeat("x", 32), sealed); ok {
		t.Error("opened with the wrong secret")
	}
	damaged := append([]byte(nil), sealed...)
	damaged[len(damaged)-1] ^= 1
	if _, ok := OpenRefresh(secret, damaged); ok {
		t.Error("opened damaged data")
	}
	for _, bad := range [][]byte{nil, {}, {1, 2, 3}} {
		if _, ok := OpenRefresh(secret, bad); ok {
			t.Errorf("opened %v", bad)
		}
	}
	// valid ciphertext of something that is not a refresh token
	junk, _ := SealRefresh(secret, "hello")
	if _, ok := OpenRefresh(secret, junk); ok {
		t.Error("opened a non-token plaintext")
	}
}
