package mentions

import (
	"reflect"
	"testing"
)

func TestExtractSplitsIDsAndUsernames(t *testing.T) {
	ids, names := Extract("hi <@u123> and <@alice> and <@u9x> <@u45>")
	if want := []string{"u123", "u45"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("ids = %v, want %v", ids, want)
	}
	// "u9x" is not a valid id (digits only after the u), so it is a username.
	if want := []string{"alice", "u9x"}; !reflect.DeepEqual(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
}

func TestExtractIgnoresNonMentions(t *testing.T) {
	ids, names := Extract("email me @ home, <@ spaced >, <@>, plain text")
	if len(ids) != 0 || len(names) != 0 {
		t.Fatalf("expected nothing, got %v %v", ids, names)
	}
}

func TestRewrite(t *testing.T) {
	users := []User{{ID: "u123", Username: "alice"}, {ID: "u456", Username: "bob"}}
	got := Rewrite("hey <@u123>, <@bob> and <@ghost>", users)
	want := "hey <@alice>, <@bob> and @ghost"
	if got != want {
		t.Fatalf("Rewrite = %q, want %q", got, want)
	}
}

func TestMap(t *testing.T) {
	m := Map([]User{{ID: "u1", Username: "a"}, {ID: "u2", Username: "b"}})
	if m["u1"] != "a" || m["u2"] != "b" || len(m) != 2 {
		t.Fatalf("unexpected map %v", m)
	}
	if Map(nil) == nil {
		t.Fatal("Map(nil) should be an empty map, not nil")
	}
}
