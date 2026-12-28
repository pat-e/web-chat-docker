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

type event struct {
	Type, Request string
	Message       json.RawMessage // a message, or the text of an error
	Me, User      db.User
	OldKey        string
	Online        []db.User
}

// next returns the next event that is not about presence.
func next(t *testing.T, conn *websocket.Conn) (e event) {
	t.Helper()
	for {
		e = event{}
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if err := conn.ReadJSON(&e); err != nil {
			t.Fatal(err)
		}
		if e.Type != "presence" {
			return e
		}
	}
}

func nextMessage(t *testing.T, conn *websocket.Conn) (m db.Message) {
	t.Helper()
	e := next(t, conn)
	if e.Type != "message" {
		t.Fatalf("got %s %s", e.Type, e.Message)
	}
	if err := json.Unmarshal(e.Message, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func say(t *testing.T, conn *websocket.Conn, v object) {
	t.Helper()
	if err := conn.WriteJSON(v); err != nil {
		t.Fatal(err)
	}
}

// quiet checks that nothing but presence arrived before now.
func quiet(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	say(t, conn, object{"type": "ping"})
	if e := next(t, conn); e.Type != "pong" {
		t.Fatalf("got %s %s", e.Type, e.Message)
	}
}

func TestRename(t *testing.T) {
	_, address := start(t)
	test, tab, sam, kim := dial(t, address, "Test"), dial(t, address, "Test"), dial(t, address, "Sam"), dial(t, address, "Kim")
	all := []*websocket.Conn{test, tab, sam, kim}
	say(t, test, object{"type": "send", "room": "home", "text": "hello"})
	for _, conn := range all {
		nextMessage(t, conn)
	}
	say(t, test, object{"type": "send", "dm": "sam", "text": "psst"})
	for _, conn := range all[:3] {
		nextMessage(t, conn)
	}

	// The name of somebody else.
	say(t, test, object{"type": "rename", "name": "SAM", "color": 1})
	var text string
	if e := next(t, test); e.Type != "error" || e.Request != "rename" || json.Unmarshal(e.Message, &text) != nil ||
		text != "Someone is already named Sam. Sign out first to switch to that name." {
		t.Fatalf("%+v %s", e, e.Message)
	}
	quiet(t, sam)

	say(t, test, object{"type": "rename", "name": "Test2", "color": 4})
	renamed := db.User{Key: "test2", Name: "Test2", Color: 4}
	for i, conn := range all {
		if e := next(t, conn); e.Type != "user_updated" || e.OldKey != "test" || e.User != renamed {
			t.Fatalf("%+v", e)
		}
		if m := nextMessage(t, conn); m.Kind != db.KindSystem || m.Room != "home" || m.Text != "Test changed their name to Test2" {
			t.Fatalf("%+v", m)
		}
		if i < 3 {
			if m := nextMessage(t, conn); m.Kind != db.KindSystem || m.To == nil || m.To.Key != "sam" || m.From != renamed {
				t.Fatalf("%+v", m)
			}
		}
		// Then everybody hears who is here, without the old name.
		var e event
		if err := conn.ReadJSON(&e); err != nil || e.Type != "presence" || len(e.Online) != 3 || e.Online[2] != renamed {
			t.Fatalf("%+v %v", e, err)
		}
	}
	quiet(t, kim) // the other conversation is private

	// The open conversations go on, from the other tab as well.
	say(t, sam, object{"type": "send", "dm": "test2", "text": "nice name"})
	for _, conn := range all[:3] {
		if m := nextMessage(t, conn); m.To == nil || *m.To != renamed {
			t.Fatalf("%+v", m)
		}
	}
	say(t, tab, object{"type": "send", "room": "home", "text": "still me"})
	for _, conn := range all {
		if m := nextMessage(t, conn); m.From != renamed {
			t.Fatalf("%+v", m)
		}
	}

	// Only the color: no notice. Without one, the color stays.
	for _, step := range []struct {
		from *websocket.Conn
		send object
	}{
		{test, object{"type": "rename", "name": "Test2", "color": 7}},
		{tab, object{"type": "rename", "name": "TEST2"}},
	} {
		say(t, step.from, step.send)
		for _, conn := range all {
			if e := next(t, conn); e.Type != "user_updated" || e.OldKey != "test2" || e.User != (db.User{Key: "test2", Name: step.send["name"].(string), Color: 7}) {
				t.Fatalf("%+v", e)
			}
		}
	}
	for _, conn := range all {
		quiet(t, conn)
	}
}

func TestHelloKeepsColor(t *testing.T) {
	_, address := start(t)
	conn := dial(t, address, "Somebody")
	for _, step := range []struct {
		hello object
		want  int
	}{
		{object{"color": 3, "keepColor": true}, 3}, // new: the suggested color
		{object{"color": 5, "keepColor": true}, 3},
		{object{"color": -1}, 3},
		{object{}, 3},
		{object{"color": 0}, 0},
	} {
		step.hello["type"], step.hello["name"] = "hello", "Pat"
		say(t, conn, step.hello)
		if e := next(t, conn); e.Type != "welcome" || e.Me.Color != step.want {
			t.Fatalf("%v: %+v", step.hello, e.Me)
		}
	}
	say(t, conn, object{"type": "ping"})
	if e := next(t, conn); e.Type != "pong" {
		t.Fatalf("%+v", e)
	}
}

func TestRenameNeedsHello(t *testing.T) {
	_, address := start(t)
	conn, _, err := websocket.DefaultDialer.Dial(address, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	say(t, conn, object{"type": "rename", "name": "Alex", "color": 1})
	if e := next(t, conn); e.Type != "error" {
		t.Fatalf("%+v", e)
	}
}
