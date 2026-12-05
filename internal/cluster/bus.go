package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// Namespace returns a prefix that is the same for every instance of one
// deployment and different between deployments. Redis pub/sub is shared by
// all databases of a Redis server, so two deployments on different databases
// of one server would otherwise hear each other.
func Namespace(databaseURL string) string {
	sum := sha256.Sum256([]byte(databaseURL))
	return "delta:" + hex.EncodeToString(sum[:4])
}

// frame is what travels between instances.
type frame struct {
	From  string          `json:"from"`
	Rooms []string        `json:"rooms"`
	Data  json.RawMessage `json:"data"` // the websocket frame, already encoded
}

// Bus relays realtime events to the other instances through Redis pub/sub.
type Bus struct {
	rdb     *redis.Client
	self    string
	channel string
	out     chan frame
}

// NewBus creates a bus for this instance.
func NewBus(rdb *redis.Client, instanceID, namespace string) *Bus {
	return &Bus{rdb: rdb, self: instanceID, channel: namespace + ":events", out: make(chan frame, 1024)}
}

// Publish queues an event for the other instances. It never blocks the
// caller: if Redis is slow and the queue is full the event is dropped (local
// clients already got it; remote ones catch up from history).
func (b *Bus) Publish(rooms []string, data []byte) {
	select {
	case b.out <- frame{From: b.self, Rooms: rooms, Data: data}:
	default:
		slog.Warn("cluster: event queue full, event not relayed")
	}
}

// Run sends queued events and delivers events from other instances with
// deliver until ctx ends. Redis reconnects are handled by the client library.
func (b *Bus) Run(ctx context.Context, deliver func(rooms []string, data []byte)) {
	ps := b.rdb.Subscribe(ctx, b.channel)
	defer ps.Close()
	msgs := ps.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-b.out:
			raw, err := json.Marshal(f)
			if err != nil {
				continue
			}
			pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if err := b.rdb.Publish(pctx, b.channel, raw).Err(); err != nil {
				slog.Warn("cluster: relaying event", "err", err)
			}
			cancel()
		case m, ok := <-msgs:
			if !ok {
				return
			}
			if f, ok := b.decode(m.Payload); ok {
				deliver(f.Rooms, f.Data)
			}
		}
	}
}

// decode parses a relayed event and drops our own (already delivered locally).
func (b *Bus) decode(payload string) (frame, bool) {
	var f frame
	if err := json.Unmarshal([]byte(payload), &f); err != nil || f.From == b.self || len(f.Rooms) == 0 {
		return frame{}, false
	}
	return f, true
}
