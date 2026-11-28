package ws

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/auth"
)

// newTestServer serves the websocket handler through a real Gin engine. This
// guards against the gin/coder-websocket hijack incompatibility: if Accept is
// given gin's wrapped writer the upgrade fails and no frames ever arrive.
func newTestServer(t *testing.T) (*httptest.Server, *Hub) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tokens, err := auth.NewManager(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	hub := NewHub()
	r := gin.New()
	// The store is only needed after a successful IDENTIFY, which these tests
	// never reach, so a nil store is fine here.
	r.GET("/ws", Handler(&auth.Service{Tokens: tokens}, nil, hub))
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, hub
}

func dialWS(t *testing.T, srv *httptest.Server) (context.Context, *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatalf("upgrade through gin failed: %v", err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	return ctx, conn
}

func TestBadTokenIsClosedWith4001(t *testing.T) {
	srv, _ := newTestServer(t)
	ctx, conn := dialWS(t, srv)

	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"op":7,"d":{"type":"Bearer","token":"garbage"}}`)); err != nil {
		t.Fatal(err)
	}
	_, _, err := conn.Read(ctx)
	if got := websocket.CloseStatus(err); got != closeUnauthorized {
		t.Fatalf("close status = %d (err %v), want %d", got, err, closeUnauthorized)
	}
}

func TestFirstFrameMustBeIdentify(t *testing.T) {
	srv, _ := newTestServer(t)
	ctx, conn := dialWS(t, srv)

	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"op":1,"d":{"channels":["c1"]}}`)); err != nil {
		t.Fatal(err)
	}
	_, _, err := conn.Read(ctx)
	if got := websocket.CloseStatus(err); got != closeUnauthorized {
		t.Fatalf("close status = %d (err %v), want %d", got, err, closeUnauthorized)
	}
}
