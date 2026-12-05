// Package snowflake generates Discord-style ids with a one-letter type prefix:
// u user, c channel, g guild, m message.
//
// Layout of the numeric part:
// (unix seconds - Epoch) << 22 | worker << 17 | sequence << 12 | 12 random bits.
//
// The worker is the number of the server instance (0-31) that made the id.
// Instances of one cluster get distinct workers (see package cluster), so
// they can never produce the same id. The sequence counts the ids an
// instance makes within one second (modulo 32).
package snowflake

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Epoch is the custom epoch (unix seconds).
const Epoch int64 = 1620000000

// MaxWorker is the highest worker number (5 bits, so a cluster has up to 32 instances).
const MaxWorker = 31

func defaultNow() int64 { return time.Now().Unix() }

var (
	mu      sync.Mutex
	last    int64
	seq     int64
	nowFunc = defaultNow

	worker atomic.Int64
)

// SetWorker sets the worker number used for new ids.
func SetWorker(w int) error {
	if w < 0 || w > MaxWorker {
		return fmt.Errorf("snowflake: worker %d out of range 0-%d", w, MaxWorker)
	}
	worker.Store(int64(w))
	return nil
}

// Worker returns the worker number used for new ids.
func Worker() int { return int(worker.Load()) }

// next returns a timestamp that never goes backwards if the clock does
// (reflecting around the last value, 2*last - ts) and the sequence number of
// this id within that second.
func next() (ts, sq int64) {
	mu.Lock()
	defer mu.Unlock()
	ts = nowFunc()
	if ts <= last {
		ts = 2*last - ts
	}
	if ts == last {
		seq = (seq + 1) & 31
	} else {
		seq = 0
	}
	last = ts
	return ts, seq
}

// New returns a new id of the given kind ('u', 'c', 'g' or 'm').
func New(kind byte) string {
	ts, sq := next()
	bits := (ts-Epoch)<<22 | worker.Load()<<17 | sq<<12 | rand.Int64N(4096)
	return string(kind) + strconv.FormatInt(bits, 10)
}

// WorkerOf extracts the worker number from an id. It returns -1 if the id is malformed.
func WorkerOf(id string) int {
	if len(id) < 2 {
		return -1
	}
	v, err := strconv.ParseInt(id[1:], 10, 64)
	if err != nil {
		return -1
	}
	return int(v >> 17 & 31)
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
