// Package e2ee holds the small, pure pieces of the end-to-end encryption
// support: input limits and message franking.
//
// The server never sees plaintext and never interprets key material. All it
// does is store public keys, relay ciphertext, and (for abuse reports) check
// a franking proof, which shows that a revealed plaintext is really what the
// accused sender sent.
package e2ee

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
)

// Limits.
const (
	MaxDevicesPerUser   = 10
	MaxOneTimePreKeys   = 100   // accepted in one request
	MaxStoredPreKeys    = 200   // kept per device
	MaxKeyBytes         = 4096  // any single public key or signature
	MaxEnvelopeBytes    = 65536 // one ciphertext
	MaxBackupBytes      = 262144
	MaxDisappearSeconds = 365 * 24 * 3600
	MinDisappearSeconds = 5
	CommitmentBytes     = 32
	FrankingKeyBytes    = 32
	MaxEvidenceBytes    = 65536
)

// DecodeB64 decodes standard or URL-safe base64, with or without padding,
// and enforces 1..max bytes.
func DecodeB64(s string, max int) ([]byte, error) {
	if s == "" {
		return nil, errors.New("empty value")
	}
	if len(s) > base64.StdEncoding.EncodedLen(max)+4 {
		return nil, errors.New("value too long")
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			if len(b) == 0 || len(b) > max {
				return nil, fmt.Errorf("must be 1 to %d bytes", max)
			}
			return b, nil
		}
	}
	return nil, errors.New("not valid base64")
}

// EncodeB64 is the encoding used on the wire (standard, padded).
func EncodeB64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// Commitment is what the sender puts in a message: HMAC-SHA256(frankingKey, plaintext).
// The franking key is random, 32 bytes, and travels inside the encrypted payload.
func Commitment(frankingKey, plaintext []byte) []byte {
	m := hmac.New(sha256.New, frankingKey)
	m.Write(plaintext)
	return m.Sum(nil)
}

// Franker issues and checks the server's tag over a commitment.
type Franker struct{ key []byte }

// NewFranker derives the tagging key from the server secret.
func NewFranker(secret string) *Franker {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("delta-franking-v1"))
	return &Franker{key: m.Sum(nil)}
}

// Tag binds the commitment to this message, channel and sender, so a
// commitment can't be moved to another message or blamed on someone else.
func (f *Franker) Tag(commitment []byte, messageID, channelID, authorID string) []byte {
	m := hmac.New(sha256.New, f.key)
	m.Write(commitment)
	for _, s := range []string{messageID, channelID, authorID} {
		m.Write([]byte{0})
		m.Write([]byte(s))
	}
	return m.Sum(nil)
}

// Verify checks a report's evidence: the plaintext and franking key must
// reproduce the stored commitment, and the stored tag must be the one this
// server issued for that message, channel and author.
func (f *Franker) Verify(plaintext, frankingKey, commitment, tag []byte, messageID, channelID, authorID string) bool {
	if len(frankingKey) != FrankingKeyBytes || len(commitment) != CommitmentBytes {
		return false
	}
	if !hmac.Equal(Commitment(frankingKey, plaintext), commitment) {
		return false
	}
	return hmac.Equal(f.Tag(commitment, messageID, channelID, authorID), tag)
}
