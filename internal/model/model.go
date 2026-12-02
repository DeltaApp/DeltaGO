// Package model holds the domain types shared by the store, the HTTP layer
// and the websocket hub. It only depends on the standard library.
package model

import "time"

// Role flags stored in User.Roles.
const (
	RoleStaff    = 1 << 0 // user is a staff member
	RoleBot      = 1 << 1 // user is a bot
	RoleVerified = 1 << 2 // user (whether bot or not) is verified
)

// ChannelType mirrors the original ChannelTypes enum.
type ChannelType int

const (
	ChannelDM ChannelType = iota
	ChannelText
	ChannelVoice
)

// ChannelPermPublic marks a channel as readable by every guild member.
const ChannelPermPublic = 1 << 0

// User is a full user record. Password (bcrypt hash) and Token must never be
// serialised to clients; use the format package for that.
type User struct {
	ID       string
	Username string
	Handle   string
	Avatar   string
	Roles    int
	Password string
	Disabled bool
	Deleted  bool
	Bot      bool
	System   bool
	Token    string
}

// Built-in system users. They are constants, not database rows.
var (
	DeltaUser = User{
		ID: "u0", Username: "delta", Handle: "delta",
		Bot: true, System: true,
		Roles: RoleStaff | RoleBot | RoleVerified,
	}
	DeletedUser = User{
		ID: "u1", Username: "deleted", Handle: "deleted",
		System: true, Deleted: true,
		Roles: RoleVerified,
	}
)

// Guild is a community with channels and members.
type Guild struct {
	ID          string
	Name        string
	Icon        *string
	OwnerID     string
	Deleted     bool
	MemberCount int
	Members     []string // only populated by queries that need it
	Channels    []Channel
}

// Channel belongs to a guild (GuildID != nil) or is a DM (GuildID == nil).
type Channel struct {
	ID          string
	GuildID     *string
	Name        string
	Type        ChannelType
	Permissions int
	Messages    int // running message counter
	Members     []string
	StickyID    *string
	Sticky      *Message // populated by the store when StickyID is set
}

// HasMember reports whether the user is an explicit channel member.
func (c *Channel) HasMember(userID string) bool {
	for _, m := range c.Members {
		if m == userID {
			return true
		}
	}
	return false
}

// IsPublic reports whether the PUBLIC permission bit is set.
func (c *Channel) IsPublic() bool { return c.Permissions&ChannelPermPublic != 0 }

// EmbedImage is the image part of an embed.
type EmbedImage struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// Embed is rich content attached to a message.
type Embed struct {
	Type        string      `json:"type"` // image | video | link
	Title       string      `json:"title,omitempty"`
	URL         string      `json:"url,omitempty"`
	Image       *EmbedImage `json:"image,omitempty"`
	Description string      `json:"description,omitempty"`
	Thumbnail   string      `json:"thumbnail,omitempty"`
}

// Message is a chat message. Author is always populated by the store.
type Message struct {
	ID        string
	Content   string
	Embeds    []Embed
	System    bool
	Author    *User
	ChannelID string
	GuildID   *string // nil for DMs
	Ephemeral bool
	Mentions  map[string]string // user id -> username
	CreatedAt time.Time

	// End-to-end encrypted direct messages. Content is empty for them; the
	// payload for the requesting device is in Ciphertext.
	Encrypted   bool
	ExpiresAt   *time.Time
	FrankingTag []byte
	Ciphertext  *Ciphertext
}

// Ciphertext is the encrypted payload of a message for one device.
type Ciphertext struct {
	DeviceID string
	Type     int
	Body     []byte
}
