package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"web-chat-docker/internal/db"
)

func start(t *testing.T) (*Hub, string) {
	t.Helper()
	store, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := New(store)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err == nil {
			h.Serve(conn)
		}
	}))
	t.Cleanup(func() { h.Close(); server.Close(); store.Close() })
	return h, "ws" + strings.TrimPrefix(server.URL, "http")
}

func dial(t *testing.T, address, name string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(address, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.WriteJSON(object{"type": "hello", "name": name}); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, data, err := conn.ReadMessage(); err != nil || !strings.Contains(string(data), `"type":"welcome"`) {
		t.Fatal(string(data), err)
	}
	return conn
}

func TestCloseSaysGoodbye(t *testing.T) {
	h, address := start(t)
	conn := dial(t, address, "Alex")
	h.Close()
	for {
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		if !websocket.IsCloseError(err, websocket.CloseGoingAway) {
			t.Fatal(err)
		}
		break
	}
	if _, err := h.CreateRoom("late", ""); err == nil {
		t.Fatal("the hub used the store after it was closed")
	}
	late, _, err := websocket.DefaultDialer.Dial(address, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer late.Close()
	late.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := late.ReadMessage(); err == nil {
		t.Fatal("the closed hub accepted a client")
	}
}

// A client that does not read must not hold up the others.
func TestSlowClientIsDropped(t *testing.T) {
	h, address := start(t)
	dial(t, address, "Slow")
	fast := dial(t, address, "Fast")
	go func() {
		text := strings.Repeat("x", 4000)
		for range 6000 {
			h.mu.Lock()
			for c := range h.clients {
				if c.user.Key == "slow" {
					c.push(encode(object{"type": "filler", "text": text}))
				}
			}
			h.mu.Unlock()
		}
	}()
	for {
		fast.SetReadDeadline(time.Now().Add(20 * time.Second))
		var e struct {
			Type   string
			Online []db.User
		}
		_, data, err := fast.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &e); err != nil {
			t.Fatal(err)
		}
		if e.Type == "presence" && len(e.Online) == 1 && e.Online[0].Name == "Fast" {
			return
		}
	}
}
