// Package ws implements the realtime layer on native WebSockets.
//
// Protocol (JSON text frames, {"op": <int>, "d": <payload>}):
//
//	client -> server  IDENTIFY (7)  {"type":"Bearer","token":"..."}  must be the first frame
//	client -> server  JOIN (1)      {"channels":["c123", ...]}
//	client -> server  LEAVE (2)     {"channels":["c123", ...]}
//	server -> client  HELLO (0)     {"unreadMessages": {channelId: count} | 0}
//	server -> client  JOIN (1)      {"joined":["c123", ...]}
//	server -> client  MESSAGE_CREATE (3) / MESSAGE_DELETE (5)
//	server -> client  MENTION (6)   message payload, sent to the mentioned user's room
//
// Liveness uses native WebSocket ping/pong: the server pings every 5 seconds
// and drops the connection if no pong arrives within 4 seconds.
package ws

import (
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/coder/websocket"

	"deltaapp.net/server/internal/metrics"
	"deltaapp.net/server/internal/model"
)

// Opcodes of the realtime protocol.
const (
	OpHello         = 0
	OpJoin          = 1
	OpLeave         = 2
	OpMessageCreate = 3
	OpMessageUpdate = 4
	OpMessageDelete = 5
	OpMention       = 6
	OpIdentify      = 7
)

// Event is an outgoing frame.
type Event struct {
	Op int `json:"op"`
	D  any `json:"d"`
}

// Client is one authenticated websocket connection.
type Client struct {
	user    *model.User
	send    chan []byte
	closeFn func(code websocket.StatusCode, reason string)
	m       *metrics.Registry
}

// eventName is the metrics label for an opcode.
func eventName(op int) string {
	switch op {
	case OpHello:
		return "hello"
	case OpJoin:
		return "join"
	case OpMessageCreate:
		return "message_create"
	case OpMessageDelete:
		return "message_delete"
	case OpMention:
		return "mention"
	default:
		return "other"
	}
}

const sendBuffer = 64

// enqueue queues a frame without ever blocking the broadcaster. A client
// that can't keep up is disconnected instead of stalling everyone else.
func (c *Client) enqueue(b []byte) {
	select {
	case c.send <- b:
	default:
		c.m.Inc(metrics.WSSlowDisconnects)
		c.closeFn(websocket.StatusPolicyViolation, "slow consumer")
	}
}

// Send encodes and queues one event for this client.
func (c *Client) Send(ev Event) {
	b, err := json.Marshal(ev)
	if err != nil {
		slog.Error("ws: encoding event", "err", err)
		return
	}
	c.enqueue(b)
	c.m.Inc(metrics.WSEvents, "event", eventName(ev.Op))
}

// Hub tracks clients and the rooms they joined. Rooms are plain strings:
// a channel id ("c...") or a user id ("u...") for mentions.
type Hub struct {
	// Metrics is optional and may be set before the hub is used.
	Metrics *metrics.Registry
	// Relay, when set, passes every event to the other instances of the
	// cluster, which deliver it to their own clients with DeliverRemote.
	Relay Relay

	mu      sync.RWMutex
	rooms   map[string]map[*Client]struct{}
	clients map[*Client]map[string]struct{} // client -> rooms it is in
}

// NewHub creates an empty hub.
func NewHub() *Hub {
	return &Hub{
		rooms:   make(map[string]map[*Client]struct{}),
		clients: make(map[*Client]map[string]struct{}),
	}
}

func (h *Hub) register(c *Client) {
	h.mu.Lock()
	h.clients[c] = make(map[string]struct{})
	h.mu.Unlock()
}

func (h *Hub) unregister(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for room := range h.clients[c] {
		h.dropLocked(c, room)
	}
	delete(h.clients, c)
}

func (h *Hub) dropLocked(c *Client, room string) {
	if members := h.rooms[room]; members != nil {
		delete(members, c)
		if len(members) == 0 {
			delete(h.rooms, room)
		}
	}
	delete(h.clients[c], room)
}

// Join adds the client to the rooms.
func (h *Hub) Join(c *Client, rooms ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	mine, ok := h.clients[c]
	if !ok {
		return // already unregistered
	}
	for _, room := range rooms {
		if h.rooms[room] == nil {
			h.rooms[room] = make(map[*Client]struct{})
		}
		h.rooms[room][c] = struct{}{}
		mine[room] = struct{}{}
	}
}

// Leave removes the client from the rooms.
func (h *Hub) Leave(c *Client, rooms ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, room := range rooms {
		h.dropLocked(c, room)
	}
}

// Relay forwards an encoded event to the other instances of a cluster.
type Relay interface {
	Publish(rooms []string, frame []byte)
}

// Emit sends an event to everyone in one room.
func (h *Hub) Emit(room string, ev Event) { h.EmitMany([]string{room}, ev) }

// EmitMany sends an event once to every client that is in at least one of
// the rooms.
func (h *Hub) EmitMany(rooms []string, ev Event) {
	b, err := json.Marshal(ev)
	if err != nil {
		slog.Error("ws: encoding event", "err", err)
		return
	}
	h.deliver(rooms, b, eventName(ev.Op))
	if h.Relay != nil {
		h.Relay.Publish(rooms, b)
	}
}

// DeliverRemote delivers an event that another instance relayed to the clients
// of this instance. It is not relayed again.
func (h *Hub) DeliverRemote(rooms []string, frame []byte) {
	var head struct {
		Op int `json:"op"`
	}
	_ = json.Unmarshal(frame, &head)
	h.deliver(rooms, frame, eventName(head.Op))
}

// deliver queues an encoded frame for every local client in at least one of the rooms.
func (h *Hub) deliver(rooms []string, b []byte, name string) {
	h.mu.RLock()
	targets := make(map[*Client]struct{})
	for _, room := range rooms {
		for c := range h.rooms[room] {
			targets[c] = struct{}{}
		}
	}
	h.mu.RUnlock()

	for c := range targets {
		c.enqueue(b)
		h.Metrics.Inc(metrics.WSEvents, "event", name)
	}
}

// CloseAll disconnects every client, used during graceful shutdown.
func (h *Hub) CloseAll() {
	h.mu.RLock()
	all := make([]*Client, 0, len(h.clients))
	for c := range h.clients {
		all = append(all, c)
	}
	h.mu.RUnlock()
	for _, c := range all {
		c.closeFn(websocket.StatusGoingAway, "server shutting down")
	}
}
