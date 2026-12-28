package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"web-chat-docker/internal/db"
)

type live struct {
	*testing.T
	conn *websocket.Conn
}

type event struct {
	Type      string
	Me        db.User
	Rooms     []db.Room
	Partners  []db.Partner
	Online    []db.User
	Message   json.RawMessage // a message, or the text of an error
	ID        int64
	Reactions []db.Reaction
	Cleared   string
	Room, DM  string
	From      db.User
	CID       string
}

func (e event) message(t *testing.T) (m db.Message) {
	t.Helper()
	if err := json.Unmarshal(e.Message, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (s *site) connect(headers http.Header) (*websocket.Conn, *http.Response, error) {
	if s.http.Jar != nil {
		at, _ := url.Parse(s.url + "/")
		for _, c := range s.http.Jar.Cookies(at) {
			headers.Add("Cookie", c.String())
		}
	}
	return websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(s.url, "http")+"/ws", headers)
}

// upgrade returns the status of a WebSocket request.
func (s *site) upgrade(headers ...string) int {
	h := http.Header{}
	for i := 0; i < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}
	conn, r, err := s.connect(h)
	if err == nil {
		conn.Close()
	}
	if r == nil {
		s.Fatal(err)
	}
	return r.StatusCode
}

func (s *site) dial(name string) *live {
	s.Helper()
	conn, _, err := s.connect(http.Header{})
	if err != nil {
		s.Fatal(err)
	}
	s.Cleanup(func() { conn.Close() })
	l := &live{s.T, conn}
	if name != "" {
		l.send(map[string]any{"type": "hello", "name": name, "color": 2})
	}
	return l
}

func (l *live) send(v map[string]any) {
	l.Helper()
	if err := l.conn.WriteJSON(v); err != nil {
		l.Fatal(err)
	}
}

func (l *live) next() (e event) {
	l.Helper()
	l.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := l.conn.ReadJSON(&e); err != nil {
		l.Fatal(err)
	}
	return e
}

// expect skips presence events unless it waits for one.
func (l *live) expect(kind string) event {
	l.Helper()
	for {
		e := l.next()
		if e.Type == kind {
			return e
		}
		if e.Type != "presence" {
			l.Fatalf("got %s %s, want %s", e.Type, e.Message, kind)
		}
	}
}

// quiet checks that nothing but presence arrived before now.
func (l *live) quiet() {
	l.Helper()
	l.send(map[string]any{"type": "ping"})
	l.expect("pong")
}

func (l *live) online(names ...string) {
	l.Helper()
	want := strings.Join(names, ",")
	for {
		var got []string
		for _, u := range l.expect("presence").Online {
			got = append(got, u.Name)
		}
		if strings.Join(got, ",") == want {
			return
		}
	}
}

func TestRoomBroadcast(t *testing.T) {
	s := start(t, nil)
	alex, sam := s.dial("Alex"), s.dial("Sam")
	w := alex.expect("welcome")
	if w.Me.Key != "alex" || w.Me.Color != 2 || len(w.Rooms) != 3 {
		t.Fatalf("%+v", w)
	}
	sam.expect("welcome")
	alex.send(map[string]any{"type": "send", "room": "home", "text": "<b>hi</b>", "cid": "1"})
	got := sam.expect("message").message(t)
	if got.Text != "<b>hi</b>" || got.Room != "home" || got.From.Name != "Alex" || got.CID != "1" {
		t.Fatalf("%+v", got)
	}
	if own := alex.expect("message").message(t); own.ID != got.ID {
		t.Fatal(own)
	}
	// Sent again after a lost connection: only the sender hears about it.
	alex.send(map[string]any{"type": "send", "room": "home", "text": "<b>hi</b>", "cid": "1"})
	if own := alex.expect("message").message(t); own.ID != got.ID {
		t.Fatal(own)
	}
	sam.quiet()

	alex.send(map[string]any{"type": "typing", "room": "home"})
	if e := sam.expect("typing"); e.From.Name != "Alex" || e.Room != "home" {
		t.Fatalf("%+v", e)
	}
	alex.quiet()

	sam.send(map[string]any{"type": "react", "id": got.ID, "emoji": "👍"})
	for _, l := range []*live{alex, sam} {
		if e := l.expect("reactions"); e.ID != got.ID || len(e.Reactions) != 1 || e.Reactions[0].Names[0] != "Sam" {
			t.Fatalf("%+v", e)
		}
	}
	sam.send(map[string]any{"type": "react", "id": got.ID, "emoji": "👍"})
	if e := alex.expect("reactions"); len(e.Reactions) != 0 {
		t.Fatalf("%+v", e)
	}
	sam.expect("reactions")

	sam.send(map[string]any{"type": "delete", "id": got.ID})
	sam.expect("error")
	alex.send(map[string]any{"type": "delete", "id": got.ID})
	if e := sam.expect("deleted"); e.ID != got.ID || e.Room != "home" {
		t.Fatalf("%+v", e)
	}
}

func TestDirectDelivery(t *testing.T) {
	s := start(t, nil)
	phone, laptop, sam, kim := s.dial("Alex"), s.dial("alex"), s.dial("Sam"), s.dial("Kim")
	all := []*live{phone, laptop, sam, kim}
	for _, l := range all {
		l.expect("welcome")
	}
	phone.send(map[string]any{"type": "typing", "dm": "sam"})
	if e := sam.expect("typing"); e.Room != "" || e.From.Key != "alex" {
		t.Fatalf("%+v", e)
	}
	laptop.quiet()
	phone.send(map[string]any{"type": "send", "dm": "Sam", "text": "psst"})
	var id int64
	for _, l := range []*live{phone, laptop, sam} {
		m := l.expect("message").message(t)
		if m.To == nil || m.To.Key != "sam" || m.Text != "psst" {
			t.Fatalf("%+v", m)
		}
		id = m.ID
	}
	kim.send(map[string]any{"type": "react", "id": id, "emoji": "👀"})
	kim.expect("error")
	sam.send(map[string]any{"type": "react", "id": id, "emoji": "❤️"})
	for _, l := range []*live{phone, laptop, sam} {
		l.expect("reactions")
	}
	kim.quiet()

	// Unread until Sam reads it, on all of Sam's devices.
	tablet := s.dial("Sam")
	if w := tablet.expect("welcome"); len(w.Partners) != 1 || w.Partners[0].Unread != 1 || w.Partners[0].Key != "alex" {
		t.Fatalf("%+v", w.Partners)
	}
	sam.send(map[string]any{"type": "read", "dm": "alex", "id": id})
	if e := tablet.expect("read"); e.DM != "alex" || e.ID != id {
		t.Fatalf("%+v", e)
	}
	sam.quiet()
	if w := s.dial("Sam").expect("welcome"); w.Partners[0].Unread != 0 {
		t.Fatalf("%+v", w.Partners)
	}
	phone.send(map[string]any{"type": "delete", "id": id})
	for _, l := range []*live{phone, laptop, sam} {
		l.expect("deleted")
	}
	kim.quiet()
}

func TestPresence(t *testing.T) {
	s := start(t, nil)
	alex := s.dial("Alex")
	alex.expect("welcome")
	alex.online("Alex")
	sam := s.dial("Sam")
	sam.expect("welcome")
	alex.online("Alex", "Sam")
	second := s.dial("Sam")
	second.expect("welcome")
	alex.online("Alex", "Sam")
	second.conn.Close()
	sam.send(map[string]any{"type": "hello", "name": "Samuel"})
	alex.online("Alex", "Samuel")
	sam.conn.Close()
	alex.online("Alex")
}

func TestBadRequests(t *testing.T) {
	s := start(t, nil)
	l := s.dial("")
	l.send(map[string]any{"type": "send", "room": "home", "text": "who am I?"})
	l.expect("error")
	l.send(map[string]any{"type": "hello", "name": " "})
	l.expect("error")
	l.send(map[string]any{"type": "hello", "name": "Alex"})
	l.expect("welcome")
	for _, v := range []map[string]any{
		{"type": "nope"}, {}, {"type": 5}, {"type": "send", "text": "nowhere"}, {"type": "send", "room": "nope", "text": "x"}, {"type": "send", "room": "home"},
		{"type": "send", "dm": "alex", "text": "x"}, {"type": "send", "dm": "nobody", "text": "x"}, {"type": "react", "id": 1, "emoji": "👍"}, {"type": "delete", "id": -1},
	} {
		l.send(v)
		l.expect("error")
	}
	l.quiet()
	// Too much data ends the connection.
	// The server may do that before everything is written.
	l.conn.WriteJSON(map[string]any{"type": "send", "room": "home", "text": strings.Repeat("x", 100_000)})
	for {
		l.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := l.conn.ReadMessage(); err != nil {
			var closed *websocket.CloseError
			if !errors.As(err, &closed) && strings.Contains(err.Error(), "timeout") {
				t.Fatal(err)
			}
			return
		}
	}
}

func TestRoomsChanged(t *testing.T) {
	s := start(t, nil)
	alex, sam := s.dial("Alex"), s.dial("Sam")
	alex.expect("welcome")
	sam.expect("welcome")
	alex.send(map[string]any{"type": "send", "room": "random", "text": "one"})
	sam.expect("message")
	alex.expect("message")

	s.want(s.post("/admin/rooms", url.Values{"name": {"garden"}}), 303)
	if e := sam.expect("rooms_changed"); len(e.Rooms) != 4 || e.Rooms[3].Name != "garden" || e.Rooms[2].Unread != 1 || e.Cleared != "" {
		t.Fatalf("%+v", e)
	}
	if e := alex.expect("rooms_changed"); e.Rooms[2].Unread != 0 {
		t.Fatalf("%+v", e)
	}
	s.want(s.post("/admin/rooms/random/clear", nil), 303)
	if e := sam.expect("rooms_changed"); e.Cleared != "random" || e.Rooms[2].Unread != 0 {
		t.Fatalf("%+v", e)
	}
	s.want(s.post("/admin/rooms/random/delete", nil), 303)
	if e := sam.expect("rooms_changed"); len(e.Rooms) != 3 {
		t.Fatalf("%+v", e)
	}
	s.want(s.post("/admin/reset", nil), 303)
	if e := sam.expect("rooms_changed"); len(e.Rooms) != 3 || e.Rooms[2].Name != "random" || e.Cleared != "*" {
		t.Fatalf("%+v", e)
	}
	// People who are online can still be reached after a reset.
	sam.send(map[string]any{"type": "send", "dm": "alex", "text": "still there?"})
	sam.expect("message")
}

// What a page asks for over HTTP follows a new name, too.
func TestRenameHistory(t *testing.T) {
	s := start(t, nil)
	test, sam := s.dial("Test"), s.dial("Sam")
	test.expect("welcome")
	sam.expect("welcome")
	test.send(map[string]any{"type": "send", "dm": "sam", "text": "psst"})
	id := sam.expect("message").message(t).ID
	sam.send(map[string]any{"type": "read", "dm": "test", "id": id})
	sam.quiet()
	test.expect("message")
	test.send(map[string]any{"type": "rename", "name": "Zoe", "color": 2})
	test.expect("user_updated")
	sam.expect("user_updated")
	if m := sam.expect("message").message(t); m.Kind != db.KindSystem || m.To.Key != "sam" {
		t.Fatalf("%+v", m)
	}
	page := s.want(s.get("/api/messages?user=Sam&dm=zoe"), 200).body
	for _, want := range []string{`"text":"psst"`, `"name":"Zoe"`, `"kind":"system"`, "Test changed their name to Zoe"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in %s", want, page)
		}
	}
	if page := s.want(s.get("/api/messages?user=Sam&dm=test"), 200).body; strings.Contains(page, "psst") {
		t.Error(page)
	}
	if w := s.dial("Sam").expect("welcome"); len(w.Partners) != 1 || w.Partners[0].Name != "Zoe" || w.Partners[0].Unread != 0 {
		t.Fatalf("%+v", w.Partners)
	}
}

// Everybody must see all messages in the same order, whoever sends them.
func TestConcurrentOrder(t *testing.T) {
	s := start(t, nil)
	const people, each = 4, 25
	var clients []*live
	for i := range people {
		c := s.dial(fmt.Sprintf("P%d", i))
		c.expect("welcome")
		clients = append(clients, c)
	}
	var wg sync.WaitGroup
	orders := make([][]int64, people)
	for i, c := range clients {
		wg.Go(func() {
			for n := range each {
				if err := c.conn.WriteJSON(map[string]any{"type": "send", "room": "home", "text": fmt.Sprint(n)}); err != nil {
					t.Error(err)
				}
			}
		})
		wg.Go(func() {
			c.conn.SetReadDeadline(time.Now().Add(20 * time.Second))
			for len(orders[i]) < people*each {
				var e struct {
					Type    string
					Message db.Message
				}
				if err := c.conn.ReadJSON(&e); err != nil {
					t.Error(err)
					return
				}
				if e.Type == "message" {
					orders[i] = append(orders[i], e.Message.ID)
				}
			}
		})
	}
	wg.Wait()
	for i, order := range orders {
		for n, id := range order {
			if id != int64(n+1) {
				t.Fatalf("client %d got message %d at position %d", i, id, n)
			}
		}
	}
}
