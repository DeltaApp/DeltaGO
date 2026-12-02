package e2ee

import (
	"bytes"
	"strings"
	"testing"
)

func TestDecodeB64(t *testing.T) {
	for _, in := range []string{"aGVsbG8=", "aGVsbG8", "aGVsbG8_"[:7]} {
		if b, err := DecodeB64(in, 10); err != nil || string(b) != "hello" {
			t.Errorf("%q: %q %v", in, b, err)
		}
	}
	for name, in := range map[string]string{"empty": "", "garbage": "!!!!", "too long": "aGVsbG8gd29ybGQ="} {
		if _, err := DecodeB64(in, 5); err == nil {
			t.Errorf("%s should fail", name)
		}
	}
	if _, err := DecodeB64(strings.Repeat("A", 100000), 10); err == nil {
		t.Error("huge input should fail before decoding")
	}
}

func TestFrankingRoundTrip(t *testing.T) {
	f := NewFranker("a-server-secret-of-at-least-32-bytes!!")
	kf := bytes.Repeat([]byte{7}, FrankingKeyBytes)
	msg := []byte("the exact payload the sender encrypted")
	c := Commitment(kf, msg)
	tag := f.Tag(c, "m1", "c1", "u1")

	if !f.Verify(msg, kf, c, tag, "m1", "c1", "u1") {
		t.Fatal("honest report must verify")
	}
	cases := map[string]bool{
		"edited plaintext": f.Verify([]byte("something else"), kf, c, tag, "m1", "c1", "u1"),
		"wrong key":        f.Verify(msg, bytes.Repeat([]byte{8}, 32), c, tag, "m1", "c1", "u1"),
		"other message":    f.Verify(msg, kf, c, tag, "m2", "c1", "u1"),
		"other channel":    f.Verify(msg, kf, c, tag, "m1", "c2", "u1"),
		"other author":     f.Verify(msg, kf, c, tag, "m1", "c1", "u2"),
		"forged tag":       f.Verify(msg, kf, c, bytes.Repeat([]byte{1}, 32), "m1", "c1", "u1"),
		"short key":        f.Verify(msg, kf[:16], c, tag, "m1", "c1", "u1"),
	}
	for name, ok := range cases {
		if ok {
			t.Errorf("%s must not verify", name)
		}
	}
	// a different server secret issues different tags
	if NewFranker("another-secret-another-secret-123456").Verify(msg, kf, c, tag, "m1", "c1", "u1") {
		t.Error("tag from another server must not verify")
	}
}
