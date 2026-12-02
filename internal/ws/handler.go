package ws

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/auth"
	"deltaapp.net/server/internal/metrics"
	"deltaapp.net/server/internal/model"
	"deltaapp.net/server/internal/store"
)

const (
	identifyTimeout = 10 * time.Second
	pingInterval    = 5 * time.Second
	pingTimeout     = 4 * time.Second
	writeTimeout    = 10 * time.Second
	maxUnread       = 150

	// Application-defined close code for failed authentication.
	closeUnauthorized websocket.StatusCode = 4001
	// Application-defined close code: the deviceId in IDENTIFY is not one of the user's devices.
	closeUnknownDevice websocket.StatusCode = 4004
)

type inbound struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d"`
}

type channelsPayload struct {
	Channels []string `json:"channels"`
}

// Handler upgrades GET /ws to a websocket connection.
func Handler(a *auth.Service, s *store.Store, hub *Hub) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Accept must get the raw http.ResponseWriter: it calls gin's
		// WriteHeaderNow() and then Hijack(), and gin >= 1.11 refuses to
		// hijack a writer that has already been written to.
		var w http.ResponseWriter = c.Writer
		if u, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
			w = u.Unwrap()
		}
		conn, err := websocket.Accept(w, c.Request, &websocket.AcceptOptions{
			// The original accepted any origin; authentication happens in
			// the IDENTIFY frame, not through cookies, so this is safe.
			OriginPatterns: []string{"*"},
		})
		if err != nil {
			slog.Warn("ws: upgrade failed", "err", err)
			return // Accept already wrote the HTTP error
		}
		defer conn.CloseNow() //nolint:errcheck

		ctx, cancel := context.WithCancel(c.Request.Context())
		defer cancel()

		user, deviceID := identify(ctx, conn, a, s)
		if user == nil {
			hub.Metrics.Inc(metrics.WSConnects, "outcome", "rejected")
			return
		}
		hub.Metrics.Inc(metrics.WSConnects, "outcome", "accepted")
		hub.Metrics.AddGauge(metrics.WSConnections, 1)
		defer hub.Metrics.AddGauge(metrics.WSConnections, -1)

		var once sync.Once
		client := &Client{
			user: user,
			m:    hub.Metrics,
			send: make(chan []byte, sendBuffer),
			closeFn: func(code websocket.StatusCode, reason string) {
				once.Do(func() {
					cancel()
					go conn.Close(code, reason) //nolint:errcheck
				})
			},
		}
		hub.register(client)
		defer hub.unregister(client)

		slog.Info("ws connected", "user", user.Username, "id", user.ID)
		defer slog.Info("ws disconnected", "user", user.Username, "id", user.ID)

		// Own room: mentions and DMs addressed to this user.
		hub.Join(client, user.ID)
		// Own device room: end-to-end encrypted messages are delivered per device.
		if deviceID != "" {
			hub.Join(client, deviceID)
			s.TouchDevice(ctx, deviceID)
		}
		sendHello(ctx, s, client)

		go writeLoop(ctx, conn, client)
		go pingLoop(ctx, conn, client)

		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			handleFrame(ctx, s, hub, client, data)
		}
	}
}

// identify waits for the IDENTIFY frame and authenticates it.
func identify(ctx context.Context, conn *websocket.Conn, a *auth.Service, s *store.Store) (*model.User, string) {
	ictx, cancel := context.WithTimeout(ctx, identifyTimeout)
	defer cancel()

	_, data, err := conn.Read(ictx)
	if err != nil {
		conn.Close(closeUnauthorized, "identify timeout") //nolint:errcheck
		return nil, ""
	}
	var in inbound
	var d struct {
		Type  string `json:"type"`
		Token string `json:"token"`
		// DeviceID is optional: set it to receive end-to-end encrypted messages.
		DeviceID string `json:"deviceId"`
	}
	if json.Unmarshal(data, &in) != nil || in.Op != OpIdentify || json.Unmarshal(in.D, &d) != nil {
		conn.Close(closeUnauthorized, "expected IDENTIFY") //nolint:errcheck
		return nil, ""
	}
	if d.Type == "" {
		d.Type = "Bearer"
	}
	if d.Type != "Bearer" || d.Token == "" {
		conn.Close(closeUnauthorized, "unauthorized") //nolint:errcheck
		return nil, ""
	}
	user := a.UserFromToken(ctx, d.Token)
	if user == nil || user.Disabled || user.Deleted {
		conn.Close(closeUnauthorized, "unauthorized") //nolint:errcheck
		return nil, ""
	}
	if d.DeviceID != "" {
		owner, err := s.DeviceOwner(ctx, d.DeviceID)
		if err != nil || owner != user.ID {
			conn.Close(closeUnknownDevice, "unknown device") //nolint:errcheck
			return nil, ""
		}
	}
	return user, d.DeviceID
}

// sendHello reports unread counts per channel.
func sendHello(ctx context.Context, s *store.Store, c *Client) {
	counts, err := s.UnreadCounts(ctx, c.user.ID)
	if err != nil {
		slog.Error("ws: loading unread counts", "err", err)
	}
	if err != nil || len(counts) == 0 {
		c.Send(Event{Op: OpHello, D: map[string]any{"unreadMessages": 0}})
		return
	}
	unread := make(map[string]int, len(counts))
	for ch, n := range counts {
		// Parity with the original, whose counter started at 1 and was then
		// incremented for the first message too: the value is n+1, capped at 150.
		v := n + 1
		if v > maxUnread {
			v = maxUnread
		}
		unread[ch] = v
	}
	c.Send(Event{Op: OpHello, D: map[string]any{"unreadMessages": unread}})
}

func handleFrame(ctx context.Context, s *store.Store, hub *Hub, c *Client, data []byte) {
	var in inbound
	if json.Unmarshal(data, &in) != nil {
		return
	}
	switch in.Op {
	case OpJoin:
		var p channelsPayload
		if json.Unmarshal(in.D, &p) != nil || len(p.Channels) == 0 {
			return
		}
		ids := filterChannelIDs(p.Channels)
		if len(ids) == 0 {
			return
		}
		channels, err := s.ChannelsByIDs(ctx, ids)
		if err != nil {
			slog.Error("ws: loading channels", "err", err)
			return
		}
		joined := make([]string, 0, len(channels))
		for i := range channels {
			if channels[i].HasMember(c.user.ID) || channels[i].IsPublic() {
				joined = append(joined, channels[i].ID)
			}
		}
		hub.Join(c, joined...)
		c.Send(Event{Op: OpJoin, D: map[string]any{"joined": joined}})
	case OpLeave:
		var p channelsPayload
		if json.Unmarshal(in.D, &p) != nil || len(p.Channels) == 0 {
			return
		}
		hub.Leave(c, filterChannelIDs(p.Channels)...)
	}
}

// filterChannelIDs keeps only ids that look like channel ids ("c..."), so a
// client can't subscribe to user rooms ("u...") of other people.
func filterChannelIDs(ids []string) []string {
	out := ids[:0:0]
	for _, id := range ids {
		if strings.HasPrefix(id, "c") {
			out = append(out, id)
		}
	}
	return out
}

func writeLoop(ctx context.Context, conn *websocket.Conn, c *Client) {
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-c.send:
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := conn.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				c.closeFn(websocket.StatusInternalError, "write failed")
				return
			}
		}
	}
}

func pingLoop(ctx context.Context, conn *websocket.Conn, c *Client) {
	t := time.NewTicker(pingInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, pingTimeout)
			err := conn.Ping(pctx)
			cancel()
			if err != nil {
				c.closeFn(websocket.StatusPolicyViolation, "heartbeat timeout")
				return
			}
		}
	}
}
