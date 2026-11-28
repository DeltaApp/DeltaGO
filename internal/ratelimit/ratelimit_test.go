package ratelimit

import (
	"testing"
	"time"
)

func fakeClock(start time.Time) (*time.Time, func() time.Time) {
	now := start
	return &now, func() time.Time { return now }
}

func TestAllowUpToLimitThenBlock(t *testing.T) {
	l := New(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !l.Allow("k") {
			t.Fatalf("hit %d should be allowed", i+1)
		}
	}
	if l.Allow("k") {
		t.Fatal("4th hit should be blocked")
	}
}

func TestWindowResets(t *testing.T) {
	now, clock := fakeClock(time.Unix(1000, 0))
	l := New(1, time.Minute)
	l.now = clock

	if !l.Allow("k") || l.Allow("k") {
		t.Fatal("expected one allowed hit then a block")
	}
	*now = now.Add(61 * time.Second)
	if !l.Allow("k") {
		t.Fatal("hit after the window should be allowed again")
	}
}

func TestKeysAreIndependent(t *testing.T) {
	l := New(1, time.Minute)
	if !l.Allow("a") || !l.Allow("b") {
		t.Fatal("different keys must not share a bucket")
	}
}

func TestZeroLimitBlocksEverything(t *testing.T) {
	l := New(0, time.Minute)
	if l.Allow("k") {
		t.Fatal("limit 0 must reject every request")
	}
}

func TestExpiredBucketsAreSwept(t *testing.T) {
	now, clock := fakeClock(time.Unix(1000, 0))
	l := New(5, time.Minute)
	l.now = clock

	for _, k := range []string{"a", "b", "c"} {
		l.Allow(k)
	}
	*now = now.Add(5 * time.Minute)
	l.Allow("d")

	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) != 1 {
		t.Fatalf("expected only the fresh bucket to remain, have %d", len(l.buckets))
	}
}

func TestIPKey(t *testing.T) {
	cases := map[string]string{
		"203.0.113.7":                            "203.0.113.7",
		"::ffff:203.0.113.7":                     "203.0.113.7",
		"2001:db8:1234:5678:aaaa:bbbb:cccc:dddd": "2001:db8:1234:5600::/56",
		"2001:db8:1234:56ff:1111:2222:3333:4444": "2001:db8:1234:5600::/56",
		"not-an-ip":                              "not-an-ip",
	}
	for in, want := range cases {
		if got := IPKey(in); got != want {
			t.Errorf("IPKey(%q) = %q, want %q", in, got, want)
		}
	}
}
