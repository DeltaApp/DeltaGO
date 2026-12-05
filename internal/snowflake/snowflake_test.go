package snowflake

import (
	"strconv"
	"testing"
)

func TestNewHasPrefixAndNumericBody(t *testing.T) {
	for _, kind := range []byte{'u', 'c', 'g', 'm'} {
		id := New(kind)
		if id[0] != kind {
			t.Fatalf("id %q should start with %q", id, kind)
		}
		if _, err := strconv.ParseInt(id[1:], 10, 64); err != nil {
			t.Fatalf("id %q body is not numeric: %v", id, err)
		}
	}
}

func TestTimestampRoundTrip(t *testing.T) {
	nowFunc = func() int64 { return 1_700_000_000 }
	last, seq = 0, 0
	t.Cleanup(func() { nowFunc = defaultNow })

	id := New('m')
	if got := Timestamp(id); got != 1_700_000_000 {
		t.Fatalf("Timestamp(%q) = %d, want 1700000000", id, got)
	}
}

func TestTimestampNeverGoesBackwards(t *testing.T) {
	last = 0
	t.Cleanup(func() { nowFunc = defaultNow })

	nowFunc = func() int64 { return 1_700_000_100 }
	first := New('m')
	// Clock jumps back by 50 seconds.
	nowFunc = func() int64 { return 1_700_000_050 }
	second := New('m')

	if Timestamp(second) < Timestamp(first) {
		t.Fatalf("timestamp went backwards: %d < %d", Timestamp(second), Timestamp(first))
	}
}

func TestTimestampMalformed(t *testing.T) {
	for _, id := range []string{"", "u", "uabc", "u-"} {
		if got := Timestamp(id); got != 0 {
			t.Errorf("Timestamp(%q) = %d, want 0", id, got)
		}
	}
}

func TestIDsMostlyUnique(t *testing.T) {
	seen := make(map[string]struct{})
	dupes := 0
	for i := 0; i < 500; i++ {
		id := New('m')
		if _, ok := seen[id]; ok {
			dupes++
		}
		seen[id] = struct{}{}
	}
	// 12 random bits per second: collisions are possible by design, but 500
	// ids in a few milliseconds should not collide wholesale.
	if dupes > 50 {
		t.Fatalf("too many duplicate ids: %d", dupes)
	}
}

func TestWorkerBitsAndRange(t *testing.T) {
	t.Cleanup(func() { _ = SetWorker(0) })
	for _, w := range []int{0, 1, 17, MaxWorker} {
		if err := SetWorker(w); err != nil {
			t.Fatal(err)
		}
		id := New('m')
		if got := WorkerOf(id); got != w || Worker() != w {
			t.Errorf("worker %d: WorkerOf=%d Worker=%d", w, got, Worker())
		}
	}
	for _, bad := range []int{-1, MaxWorker + 1, 1000} {
		if SetWorker(bad) == nil {
			t.Errorf("SetWorker(%d) should fail", bad)
		}
	}
	if WorkerOf("m") != -1 || WorkerOf("mabc") != -1 {
		t.Error("malformed ids must give -1")
	}
}

func TestInstancesNeverCollide(t *testing.T) {
	nowFunc = func() int64 { return 1_700_000_000 } // everything in one second
	last, seq = 0, 0
	t.Cleanup(func() { nowFunc = defaultNow; _ = SetWorker(0) })

	seen := map[string]int{}
	for w := 0; w <= MaxWorker; w++ {
		_ = SetWorker(w)
		for i := 0; i < 20; i++ {
			id := New('m')
			if prev, dup := seen[id]; dup {
				t.Fatalf("id %s made by worker %d and %d", id, prev, w)
			}
			seen[id] = w
		}
	}
}

func TestSequenceCountsWithinASecond(t *testing.T) {
	nowFunc = func() int64 { return 1_700_000_000 }
	last, seq = 0, 0
	t.Cleanup(func() { nowFunc = defaultNow })
	for want := int64(0); want < 5; want++ {
		id := New('m')
		v, _ := strconv.ParseInt(id[1:], 10, 64)
		if got := v >> 12 & 31; got != want {
			t.Fatalf("id %d of the second: sequence %d, want %d", want, got, want)
		}
	}
}
