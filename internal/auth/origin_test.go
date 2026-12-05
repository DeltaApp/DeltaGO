package auth

import (
	"reflect"
	"testing"
)

func TestParseOrigins(t *testing.T) {
	got, err := ParseOrigins(" https://App.Example.com/ , http://localhost:1420,https://app.example.com,,http://127.0.0.1:5173 ")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://app.example.com", "http://localhost:1420", "http://127.0.0.1:5173"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got, err := ParseOrigins(""); err != nil || len(got) != 0 {
		t.Fatalf("empty list: %v %v", got, err)
	}
}

func TestParseOriginsRejects(t *testing.T) {
	for _, bad := range []string{
		"*", "app.example.com", "https://app.example.com/path", "https://u:p@app.example.com",
		"https://app.example.com?x=1", "http://app.example.com", "ftp://app.example.com",
		"tauri://localhost", "https://",
	} {
		if _, err := ParseOrigins(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestOriginAllowed(t *testing.T) {
	allowed := []string{"https://app.example.com", "http://localhost:1420"}
	for origin, want := range map[string]bool{
		"https://app.example.com":      true,
		"https://APP.example.com":      true,
		"https://app.example.com/":     true,
		"https://evil.example.com":     false,
		"https://app.example.com.evil": false,
		"http://app.example.com":       false,
		"http://localhost:1420":        true,
		"http://localhost:1421":        false,
		"null":                         false,
		"":                             false,
	} {
		if got := OriginAllowed(allowed, origin); got != want {
			t.Errorf("OriginAllowed(%q) = %v, want %v", origin, got, want)
		}
	}
	if OriginAllowed(nil, "https://app.example.com") {
		t.Error("empty list must allow nothing")
	}
}
