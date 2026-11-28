package model

import (
	"fmt"
	"strconv"
	"strings"
)

// ValidUsername reports whether s is an acceptable (already lower-cased)
// username: 3-32 chars of a-z 0-9 - _ . and not starting with - _ or .
//
// This is the RE2-friendly equivalent of the original /^(?![-_.])[a-z0-9-_.]{3,32}$/.
func ValidUsername(s string) bool {
	if len(s) < 3 || len(s) > 32 {
		return false
	}
	if strings.ContainsRune("-_.", rune(s[0])) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

// DefaultAvatar picks one of the five bundled avatars from the numeric part
// of the user id, like the original (parseInt(id.slice(1)) % 5).
func DefaultAvatar(apiOrigin, userID string) string {
	n := uint64(0)
	if len(userID) > 1 {
		n, _ = strconv.ParseUint(userID[1:], 10, 64)
	}
	return fmt.Sprintf("https://%s/images/delta-%d.png", apiOrigin, n%5)
}
