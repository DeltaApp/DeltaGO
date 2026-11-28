package model

import (
	"reflect"
	"testing"
)

func TestRolesRoundTrip(t *testing.T) {
	value := RoleStaff | RoleVerified
	names := RolesFromValue(value)
	if want := []string{"STAFF", "VERIFIED"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("RolesFromValue = %v, want %v", names, want)
	}
	if got := ValueFromRoles(names); got != value {
		t.Fatalf("ValueFromRoles = %d, want %d", got, value)
	}
}

func TestRolesEdgeCases(t *testing.T) {
	if got := RolesFromValue(0); len(got) != 0 {
		t.Fatalf("no flags should give no roles, got %v", got)
	}
	if got := ValueFromRoles([]string{"NOPE", "BOT"}); got != RoleBot {
		t.Fatalf("unknown roles should be ignored, got %d", got)
	}
	if got := RolesFromValue(DeltaUser.Roles); len(got) != 3 {
		t.Fatalf("delta should have all three roles, got %v", got)
	}
}

func TestValidUsername(t *testing.T) {
	valid := []string{"abc", "a-b", "a_b.c", "user123", "a1b", "abcdefghijklmnopqrstuvwxyz012345"}
	invalid := []string{"", "ab", "-abc", "_abc", ".abc", "ABC", "has space", "emoji😀", "abcdefghijklmnopqrstuvwxyz0123456", "a@b"}
	for _, s := range valid {
		if !ValidUsername(s) {
			t.Errorf("ValidUsername(%q) = false, want true", s)
		}
	}
	for _, s := range invalid {
		if ValidUsername(s) {
			t.Errorf("ValidUsername(%q) = true, want false", s)
		}
	}
}

func TestDefaultAvatar(t *testing.T) {
	// 10 % 5 = 0, 13 % 5 = 3
	if got := DefaultAvatar("api.example.com", "u10"); got != "https://api.example.com/images/delta-0.png" {
		t.Errorf("got %q", got)
	}
	if got := DefaultAvatar("api.example.com", "u13"); got != "https://api.example.com/images/delta-3.png" {
		t.Errorf("got %q", got)
	}
	// Malformed ids fall back to avatar 0 instead of panicking.
	if got := DefaultAvatar("h", ""); got != "https://h/images/delta-0.png" {
		t.Errorf("got %q", got)
	}
}

func TestChannelAccessHelpers(t *testing.T) {
	c := Channel{Members: []string{"u1", "u2"}, Permissions: ChannelPermPublic}
	if !c.HasMember("u2") || c.HasMember("u3") {
		t.Error("HasMember wrong")
	}
	if !c.IsPublic() {
		t.Error("IsPublic should be true")
	}
	if (&Channel{}).IsPublic() {
		t.Error("zero channel must not be public")
	}
}
