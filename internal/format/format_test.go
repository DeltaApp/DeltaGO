package format

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"deltaapp.net/server/internal/model"
)

func TestPublicUserHidesSecrets(t *testing.T) {
	u := &model.User{
		ID: "u5", Username: "alice", Handle: "alice@x", Password: "$2a$hash", Token: "jwt",
		Roles: model.RoleVerified,
	}
	b, err := json.Marshal(PublicUser(u))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, leak := range []string{"$2a$hash", "jwt", "alice@x", "handle", "password", "token"} {
		if strings.Contains(s, leak) {
			t.Errorf("public user JSON leaks %q: %s", leak, s)
		}
	}
}

func TestMeUserMasksPasswordAndIncludesHandle(t *testing.T) {
	u := &model.User{ID: "u5", Username: "alice", Handle: "alice@x", Password: "$2a$hash", Token: "jwt"}
	b, _ := json.Marshal(MeUser(u, nil))
	s := string(b)
	if strings.Contains(s, "$2a$hash") || strings.Contains(s, `"jwt"`) {
		t.Fatalf("me JSON leaks secrets: %s", s)
	}
	if !strings.Contains(s, `"password":"********"`) || !strings.Contains(s, `"handle":"alice@x"`) {
		t.Fatalf("me JSON missing masked password or handle: %s", s)
	}
	if !strings.Contains(s, `"guilds":[]`) {
		t.Fatalf("guilds should be an empty array, not null: %s", s)
	}
}

func TestMessageSubstitutesDeletedAuthor(t *testing.T) {
	m := &model.Message{ID: "m1", Author: &model.User{ID: "u9", Username: "gone", Deleted: true}}
	got := MessageOf(m)
	if got.Author.ID != model.DeletedUser.ID || got.Author.Username != "deleted" {
		t.Fatalf("deleted author should be replaced, got %+v", got.Author)
	}
	if got := MessageOf(&model.Message{ID: "m2"}); got.Author.ID != model.DeletedUser.ID {
		t.Fatal("missing author should also become the deleted user")
	}
}

func TestMessageNeverEmitsNullCollections(t *testing.T) {
	m := &model.Message{
		ID: "m1", Author: &model.User{ID: "u1", Username: "a"},
		CreatedAt: time.Unix(0, 0).UTC(),
	}
	b, _ := json.Marshal(MessageOf(m))
	s := string(b)
	if !strings.Contains(s, `"embeds":[]`) || !strings.Contains(s, `"mentions":{}`) {
		t.Fatalf("embeds/mentions should be empty, not null: %s", s)
	}
	if !strings.Contains(s, `"guildId":null`) {
		t.Fatalf("DM guildId should be null: %s", s)
	}
}

func TestChannelIncludesSticky(t *testing.T) {
	c := &model.Channel{
		ID: "c1", Name: "general", Permissions: model.ChannelPermPublic,
		Sticky: &model.Message{ID: "m1", Author: &model.User{ID: "u1"}},
	}
	got := ChannelOf(c)
	if got.StickyMessage == nil || got.StickyMessage.ID != "m1" {
		t.Fatalf("sticky message missing: %+v", got)
	}
	if got.Members == nil {
		t.Fatal("members should be an empty slice, not nil")
	}
	if ChannelOf(&model.Channel{ID: "c2"}).StickyMessage != nil {
		t.Fatal("no sticky should format as nil")
	}
}

func TestGuildViews(t *testing.T) {
	icon := "icon.png"
	g := &model.Guild{ID: "g1", Name: "Guild", Icon: &icon, OwnerID: "u1", MemberCount: 3,
		Channels: []model.Channel{{ID: "c1", Name: "general"}}}

	full := GuildOf(g)
	if len(full.Channels) != 1 || full.MemberCount != 3 || full.OwnerID != "u1" {
		t.Fatalf("unexpected full guild: %+v", full)
	}
	pub, _ := json.Marshal(PublicGuildOf(g))
	for _, hidden := range []string{"ownerId", "channels", "members\""} {
		if strings.Contains(string(pub), hidden) {
			t.Errorf("public guild must not expose %q: %s", hidden, pub)
		}
	}
}

func TestChannelExposesGuildAndType(t *testing.T) {
	g := "g1"
	out := ChannelOf(&model.Channel{ID: "c1", GuildID: &g, Type: model.ChannelText})
	if out.GuildID == nil || *out.GuildID != "g1" || out.Type != 1 {
		t.Fatalf("guildId/type missing: %+v", out)
	}
	if dm := ChannelOf(&model.Channel{ID: "c2", Type: model.ChannelDM}); dm.GuildID != nil || dm.Type != 0 {
		t.Fatalf("DM channel: %+v", dm)
	}
}
