// Package snowflake generates Discord-style ids with a one-letter type prefix:
// u user, c channel, g guild, m message.
//
// Layout of the numeric part (same as the original implementation):
// (unix seconds - Epoch) << 22 | worker << 17 | sequence << 12 | 12 random bits.
// Worker and sequence are always zero.
package snowflake

import (
	"math/rand/v2"
	"strconv"
	"sync"
	"time"
)

// Epoch is the custom epoch (unix seconds).
const Epoch int64 = 1620000000

func defaultNow() int64 { return time.Now().Unix() }

var (
	mu      sync.Mutex
	last    int64
	nowFunc = defaultNow
)

// timestamp keeps timestamps from going backwards if the clock does, using
// the same reflection trick as the original (2*last - ts).
func timestamp() int64 {
	mu.Lock()
	defer mu.Unlock()
	ts := nowFunc()
	if ts <= last {
		ts = 2*last - ts
	}
	last = ts
	return ts
}

// New returns a new id of the given kind ('u', 'c', 'g' or 'm').
func New(kind byte) string {
	bits := (timestamp()-Epoch)<<22 | rand.Int64N(4096)
	return string(kind) + strconv.FormatInt(bits, 10)
}

// Timestamp extracts the creation time (unix seconds) from an id.
// It returns 0 if the id is malformed.
func Timestamp(id string) int64 {
	if len(id) < 2 {
		return 0
	}
	v, err := strconv.ParseInt(id[1:], 10, 64)
	if err != nil {
		return 0
	}
	return v>>22 + Epoch
}
