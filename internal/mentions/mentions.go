// Package mentions parses <@...> user mentions in message content.
//
// A mention is either a user id (<@u123>) or a username (<@alice>).
package mentions

import "regexp"

var (
	tokenRe = regexp.MustCompile(`<@\w+>`)
	idRe    = regexp.MustCompile(`^u\d+$`)
)

// User is a resolved mention target.
type User struct {
	ID       string
	Username string
}

// Extract returns the user ids and the usernames mentioned in content.
func Extract(content string) (ids, usernames []string) {
	for _, tok := range tokenRe.FindAllString(content, -1) {
		inner := tok[2 : len(tok)-1]
		if idRe.MatchString(inner) {
			ids = append(ids, inner)
		} else {
			usernames = append(usernames, inner)
		}
	}
	return ids, usernames
}

// Rewrite normalises every mention to <@username> when it resolves to one of
// users (matched by id or username). Unresolved mentions become plain @text.
func Rewrite(content string, users []User) string {
	return tokenRe.ReplaceAllStringFunc(content, func(tok string) string {
		inner := tok[2 : len(tok)-1]
		for _, u := range users {
			if u.ID == inner || u.Username == inner {
				return "<@" + u.Username + ">"
			}
		}
		return "@" + inner
	})
}

// Map returns the id -> username map stored on the message.
func Map(users []User) map[string]string {
	m := make(map[string]string, len(users))
	for _, u := range users {
		m[u.ID] = u.Username
	}
	return m
}
