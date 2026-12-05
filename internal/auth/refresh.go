package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

// Refresh tokens are opaque random strings, not JWTs, so one can never be
// mistaken for an access token. The server keeps only their SHA-256: a leaked
// database does not leak usable tokens.
const (
	refreshPrefix = "dr1_" // lets secret scanners spot a leaked token
	refreshBytes  = 32
)

var refreshLen = len(refreshPrefix) + base64.RawURLEncoding.EncodedLen(refreshBytes)

// NewRefreshToken makes a refresh token and the hash to store for it.
func NewRefreshToken() (token string, hash []byte, err error) {
	b := make([]byte, refreshBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	token = refreshPrefix + base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(token))
	return token, h[:], nil
}

// HashRefreshToken returns the hash to look a presented token up by. ok is
// false when the string cannot be a refresh token, so junk never reaches the
// database.
func HashRefreshToken(token string) (hash []byte, ok bool) {
	if len(token) != refreshLen || !strings.HasPrefix(token, refreshPrefix) {
		return nil, false
	}
	h := sha256.Sum256([]byte(token))
	return h[:], true
}

// NewSessionID makes an unguessable session id ("s" + 32 hex characters).
func NewSessionID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "s" + hex.EncodeToString(b), nil
}

// replayKey derives the key that protects a refresh token while the server
// keeps it for a retried refresh. It depends on JWT_SECRET, so a copy of the
// database alone does not reveal tokens.
func replayKey(secret string) []byte {
	h := sha256.Sum256([]byte("delta/refresh-replay/v1\x00" + secret))
	return h[:]
}

// SealRefresh encrypts a refresh token (AES-256-GCM, random nonce in front).
func SealRefresh(secret, token string) ([]byte, error) {
	block, err := aes.NewCipher(replayKey(secret))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(token), nil), nil
}

// OpenRefresh decrypts what SealRefresh made. ok is false for anything else
// (wrong secret, damaged or empty data), and for text that is not a refresh token.
func OpenRefresh(secret string, sealed []byte) (token string, ok bool) {
	block, err := aes.NewCipher(replayKey(secret))
	if err != nil {
		return "", false
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(sealed) < gcm.NonceSize() {
		return "", false
	}
	nonce, body := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, body, nil)
	if err != nil {
		return "", false
	}
	if _, valid := HashRefreshToken(string(plain)); !valid {
		return "", false
	}
	return string(plain), true
}
