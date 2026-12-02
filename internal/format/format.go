// Package format turns domain models into the JSON shapes the API returns.
// It never exposes password hashes or tokens.
package format

import (
	"encoding/base64"
	"time"

	"deltaapp.net/server/internal/model"
)

// User is the public view of a user.
type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Avatar   string `json:"avatar"`
	Roles    int    `json:"roles"`
	Disabled bool   `json:"disabled"`
	Deleted  bool   `json:"deleted"`
	Bot      bool   `json:"bot"`
	System   bool   `json:"system"`
}

// Me is what a user sees about themselves (GET /users/@me).
type Me struct {
	User
	Handle   string  `json:"handle"`
	Password string  `json:"password"` // always masked
	Guilds   []Guild `json:"guilds"`
}

// Message is the public view of a message.
type Message struct {
	ID        string            `json:"id"`
	Content   string            `json:"content"`
	Embeds    []model.Embed     `json:"embeds"`
	System    bool              `json:"system"`
	Author    User              `json:"author"`
	ChannelID string            `json:"channelId"`
	GuildID   *string           `json:"guildId"`
	Ephemeral bool              `json:"ephemeral"`
	CreatedAt time.Time         `json:"createdAt"`
	Mentions  map[string]string `json:"mentions"`

	// Only on end-to-end encrypted messages (direct messages).
	Encrypted   bool        `json:"encrypted,omitempty"`
	ExpiresAt   *time.Time  `json:"expiresAt,omitempty"`
	FrankingTag string      `json:"frankingTag,omitempty"`
	Ciphertext  *Ciphertext `json:"ciphertext,omitempty"`
}

// Ciphertext is the payload for the requesting device. Body is base64.
type Ciphertext struct {
	DeviceID string `json:"deviceId"`
	Type     int    `json:"type"`
	Body     string `json:"body"`
}

// Channel is the public view of a channel.
type Channel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	GuildID       *string  `json:"guildId"` // null for direct-message channels
	Type          int      `json:"type"`    // 0 DM, 1 text, 2 voice
	StickyMessage *Message `json:"stickyMessage,omitempty"`
	Messages      int      `json:"messages"`
	Members       []string `json:"members"`
	Permissions   int      `json:"permissions"`
}

// Guild is the full view of a guild, for members.
type Guild struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Icon        *string   `json:"icon"`
	MemberCount int       `json:"memberCount"`
	Members     []string  `json:"members"`
	OwnerID     string    `json:"ownerId"`
	Deleted     bool      `json:"deleted"`
	Channels    []Channel `json:"channels"`
}

// PublicGuild is the limited view shown to non-members.
type PublicGuild struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Icon        *string `json:"icon"`
	MemberCount int     `json:"memberCount"`
	Deleted     bool    `json:"deleted"`
}

// PublicUser formats a user for anyone to see.
func PublicUser(u *model.User) User {
	return User{
		ID: u.ID, Username: u.Username, Avatar: u.Avatar, Roles: u.Roles,
		Disabled: u.Disabled, Deleted: u.Deleted, Bot: u.Bot, System: u.System,
	}
}

// PublicUsers formats a list of users.
func PublicUsers(users []model.User) []User {
	out := make([]User, 0, len(users))
	for i := range users {
		out = append(out, PublicUser(&users[i]))
	}
	return out
}

// MeUser formats a user's view of themselves, including their guilds.
func MeUser(u *model.User, guilds []model.Guild) Me {
	return Me{
		User:     PublicUser(u),
		Handle:   u.Handle,
		Password: "********",
		Guilds:   Guilds(guilds),
	}
}

// MessageOf formats a message. A missing or deleted author is shown as the
// built-in "deleted" user.
func MessageOf(m *model.Message) Message {
	author := m.Author
	if author == nil || author.Deleted {
		author = &model.DeletedUser
	}
	embeds := m.Embeds
	if embeds == nil {
		embeds = []model.Embed{}
	}
	mentions := m.Mentions
	if mentions == nil {
		mentions = map[string]string{}
	}
	out := Message{
		ID: m.ID, Content: m.Content, Embeds: embeds, System: m.System,
		Author: PublicUser(author), ChannelID: m.ChannelID, GuildID: m.GuildID,
		Ephemeral: m.Ephemeral, CreatedAt: m.CreatedAt, Mentions: mentions,
	}
	if m.Encrypted {
		out.Encrypted = true
		out.ExpiresAt = m.ExpiresAt
		out.FrankingTag = base64.StdEncoding.EncodeToString(m.FrankingTag)
		if m.Ciphertext != nil {
			out.Ciphertext = &Ciphertext{
				DeviceID: m.Ciphertext.DeviceID, Type: m.Ciphertext.Type,
				Body: base64.StdEncoding.EncodeToString(m.Ciphertext.Body),
			}
		}
	}
	return out
}

// Messages formats a slice of messages (never returns nil).
func Messages(ms []model.Message) []Message {
	out := make([]Message, 0, len(ms))
	for i := range ms {
		out = append(out, MessageOf(&ms[i]))
	}
	return out
}

// ChannelOf formats a channel including its sticky message, if loaded.
func ChannelOf(c *model.Channel) Channel {
	members := c.Members
	if members == nil {
		members = []string{}
	}
	out := Channel{
		ID: c.ID, Name: c.Name, GuildID: c.GuildID, Type: int(c.Type), Messages: c.Messages,
		Members: members, Permissions: c.Permissions,
	}
	if c.Sticky != nil {
		m := MessageOf(c.Sticky)
		out.StickyMessage = &m
	}
	return out
}

// Channels formats a slice of channels (never returns nil).
func Channels(cs []model.Channel) []Channel {
	out := make([]Channel, 0, len(cs))
	for i := range cs {
		out = append(out, ChannelOf(&cs[i]))
	}
	return out
}

// GuildOf formats a guild with its channels.
func GuildOf(g *model.Guild) Guild {
	members := g.Members
	if members == nil {
		members = []string{}
	}
	return Guild{
		ID: g.ID, Name: g.Name, Icon: g.Icon, MemberCount: g.MemberCount,
		Members: members, OwnerID: g.OwnerID, Deleted: g.Deleted,
		Channels: Channels(g.Channels),
	}
}

// Guilds formats a slice of guilds (never returns nil).
func Guilds(gs []model.Guild) []Guild {
	out := make([]Guild, 0, len(gs))
	for i := range gs {
		out = append(out, GuildOf(&gs[i]))
	}
	return out
}

// PublicGuildOf formats the non-member view of a guild.
func PublicGuildOf(g *model.Guild) PublicGuild {
	return PublicGuild{
		ID: g.ID, Name: g.Name, Icon: g.Icon,
		MemberCount: g.MemberCount, Deleted: g.Deleted,
	}
}
