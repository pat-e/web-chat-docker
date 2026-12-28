// Package hub connects the browsers: it runs what they send and passes the
// result on to everyone who may see it.
package hub

import (
	"cmp"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"web-chat-docker/internal/db"
)

const (
	// A client this many events behind is disconnected. It reconnects and
	// reloads.
	queueSize  = 256
	writeWait  = 10 * time.Second
	pingPeriod = 25 * time.Second
	// Two missed pings.
	pongWait = 60 * time.Second
	// A message of the longest text, with every character escaped.
	readLimit = 64 << 10
)

type client struct {
	conn  *websocket.Conn
	queue chan []byte
	// The fields below belong to the hub's mutex.
	user   db.User // no key until the client says hello
	behind bool
}

// Hub knows all connected clients. One mutex covers saving and sending, so
// everybody receives events in the order in which they were saved.
type Hub struct {
	store   *db.Store
	mu      sync.Mutex
	clients map[*client]bool
	closed  bool
}

func New(store *db.Store) *Hub { return &Hub{store: store, clients: map[*client]bool{}} }

// request is anything a client can send. Which fields count depends on Type.
type request struct {
	Type string `json:"type"`
	// hello, rename
	Name  string `json:"name"`
	Color int    `json:"color"` // keeps the saved color if it is missing or negative
	// hello. Somebody new gets the color, everybody else keeps theirs.
	KeepColor bool `json:"keepColor"`
	// send, typing, read
	Room string `json:"room"`
	DM   string `json:"dm"`
	// send
	Text   string `json:"text"`
	Upload string `json:"upload"`
	CID    string `json:"cid"`
	// read, react, delete
	ID    int64  `json:"id"`
	Emoji string `json:"emoji"`
}

type object map[string]any

func (r request) conv(me db.User) (db.Conv, error) {
	if r.Room != "" {
		return db.RoomConv(r.Room), nil
	}
	return db.DMConv(me.Key, r.DM)
}

func encode(event object) []byte {
	data, err := json.Marshal(event)
	if err != nil {
		slog.Error("Cannot encode an event", "type", event["type"], "error", err)
	}
	return data
}

// Serve runs a connection until it ends.
func (h *Hub) Serve(conn *websocket.Conn) {
	defer conn.Close()
	c := &client{conn: conn, queue: make(chan []byte, queueSize)}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.clients[c] = true
	h.mu.Unlock()
	go c.write()
	defer h.remove(c)

	conn.SetReadLimit(readLimit)
	alive := func(string) error { return conn.SetReadDeadline(time.Now().Add(pongWait)) }
	alive("")
	conn.SetPongHandler(alive)
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		alive("")
		r := request{Color: -1}
		if json.Unmarshal(data, &r) != nil {
			r = request{}
		}
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return
		}
		if err := h.handle(c, r); err != nil {
			text := db.Error("Something went wrong on the server.")
			if !errors.As(err, &text) {
				slog.Error("Cannot handle a request", "type", r.Type, "error", err)
			}
			c.push(encode(object{"type": "error", "request": r.Type, "message": text, "cid": r.CID}))
		}
		h.mu.Unlock()
	}
}

// write is the only place that writes data to the connection.
func (c *client) write() {
	defer c.conn.Close()
	ping := time.NewTicker(pingPeriod)
	defer ping.Stop()
	for {
		kind, data := websocket.PingMessage, []byte(nil)
		select {
		case <-ping.C:
		case event, open := <-c.queue:
			if !open {
				return
			}
			kind, data = websocket.TextMessage, event
		}
		c.conn.SetWriteDeadline(time.Now().Add(writeWait))
		if c.conn.WriteMessage(kind, data) != nil {
			return
		}
	}
}

// push never waits. The caller holds the hub's mutex.
func (c *client) push(event []byte) {
	if c.behind {
		return
	}
	select {
	case c.queue <- event:
	default:
		c.behind = true
		c.conn.Close() // ends the read loop, which removes the client
	}
}

func (h *Hub) remove(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.clients[c] {
		return
	}
	delete(h.clients, c)
	close(c.queue)
	if !h.online(c.user.Key) {
		h.presence()
	}
}

func (h *Hub) online(key string) bool {
	for c := range h.clients {
		if c.user.Key == key {
			return true
		}
	}
	return false
}

// send passes an event on to the clients that match.
func (h *Hub) send(event object, to func(*client) bool) {
	data := encode(event)
	for c := range h.clients {
		if c.user.Key != "" && to(c) {
			c.push(data)
		}
	}
}

func everyone(*client) bool { return true }

func audience(m db.Message) func(*client) bool {
	return func(c *client) bool { return m.VisibleTo(c.user.Key) }
}

func (h *Hub) presence() {
	people := map[string]db.User{}
	for c := range h.clients {
		if c.user.Key != "" {
			people[c.user.Key] = c.user
		}
	}
	online := make([]db.User, 0, len(people))
	for _, u := range people {
		online = append(online, u)
	}
	slices.SortFunc(online, func(a, b db.User) int { return cmp.Compare(a.Key, b.Key) })
	h.send(object{"type": "presence", "online": online}, everyone)
}

// handle runs one request. The caller holds the mutex.
func (h *Hub) handle(c *client, r request) error {
	switch {
	case r.Type == "ping":
		c.push(encode(object{"type": "pong"}))
		return nil
	case r.Type == "hello":
		return h.hello(c, r)
	case c.user.Key == "":
		return db.Error("Please enter your name first.")
	}
	switch r.Type {
	case "rename":
		return h.rename(c, r)
	case "send":
		conv, err := r.conv(c.user)
		if err != nil {
			return err
		}
		m, added, err := h.store.AddMessage(db.NewMessage{Conv: conv, From: c.user, Text: r.Text, UploadID: r.Upload, CID: r.CID})
		if err != nil {
			return err
		}
		event := object{"type": "message", "message": m}
		if !added {
			c.push(encode(event)) // everybody else has it
			return nil
		}
		h.send(event, audience(m))
	case "typing":
		conv, err := r.conv(c.user)
		if err != nil {
			return err
		}
		h.send(object{"type": "typing", "room": conv.Room, "from": c.user}, func(o *client) bool {
			return o.user.Key != c.user.Key && (conv.Room != "" || o.user.Key == conv.Peer)
		})
	case "read":
		conv, err := r.conv(c.user)
		if err != nil {
			return err
		}
		if err := h.store.MarkRead(c.user.Key, conv, r.ID); err != nil {
			return err
		}
		// The same person on another device.
		h.send(object{"type": "read", "room": conv.Room, "dm": conv.Peer, "id": r.ID}, func(o *client) bool {
			return o != c && o.user.Key == c.user.Key
		})
	case "react":
		m, err := h.store.React(r.ID, r.Emoji, c.user)
		if err != nil {
			return err
		}
		h.send(object{"type": "reactions", "id": m.ID, "reactions": m.Reactions}, audience(m))
	case "delete":
		m, err := h.store.DeleteMessage(r.ID, c.user.Key)
		if err != nil {
			return err
		}
		h.send(object{"type": "deleted", "id": m.ID, "room": m.Room, "from": m.From, "to": m.To}, audience(m))
	default:
		return db.Error("Unknown request.")
	}
	return nil
}

func (h *Hub) hello(c *client, r request) error {
	u, err := db.NewUser(r.Name, r.Color)
	if err != nil {
		return err
	}
	if u, err = h.store.SignIn(u, r.KeepColor || r.Color < 0); err != nil {
		return err
	}
	// The new color or spelling applies to all devices of the person.
	for o := range h.clients {
		if o.user.Key == u.Key {
			o.user = u
		}
	}
	c.user = u
	event, err := h.lists(u.Key)
	if err != nil {
		return err
	}
	event["type"], event["me"] = "welcome", u
	c.push(encode(event))
	h.presence()
	return nil
}

// rename changes who a person is everywhere, also in what they wrote before.
func (h *Hub) rename(c *client, r request) error {
	oldKey := c.user.Key
	if r.Color < 0 {
		r.Color = c.user.Color
	}
	u, err := db.NewUser(r.Name, r.Color)
	if err != nil {
		return err
	}
	notices, err := h.store.RenameUser(oldKey, u)
	if err != nil {
		return err
	}
	// All devices of the person.
	for o := range h.clients {
		if o.user.Key == oldKey {
			o.user = u
		}
	}
	h.send(object{"type": "user_updated", "oldKey": oldKey, "user": u}, everyone)
	for _, m := range notices {
		h.send(object{"type": "message", "message": m}, audience(m))
	}
	h.presence()
	return nil
}

// lists returns the sidebar of a person.
func (h *Hub) lists(userKey string) (object, error) {
	rooms, err := h.store.Rooms(userKey)
	if err != nil {
		return nil, err
	}
	partners, err := h.store.Partners(userKey)
	return object{"rooms": rooms, "partners": partners}, err
}

// change runs an admin action and sends everybody the new lists. cleared names
// the room that lost its messages; "*" means that everything is gone.
func (h *Hub) change(cleared string, action func() error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return errors.New("the server is stopping")
	}
	if err := action(); err != nil {
		return err
	}
	lists := map[string][]byte{}
	for c := range h.clients {
		key := c.user.Key
		if key == "" {
			continue
		}
		if lists[key] == nil {
			event, err := h.lists(key)
			if err != nil {
				return err
			}
			event["type"], event["cleared"] = "rooms_changed", cleared
			lists[key] = encode(event)
		}
		c.push(lists[key])
	}
	return nil
}

func (h *Hub) CreateRoom(name, description string) (saved string, err error) {
	err = h.change("", func() error { saved, err = h.store.CreateRoom(name, description); return err })
	return saved, err
}

func (h *Hub) ClearRoom(name string) error {
	return h.change(name, func() error { return h.store.ClearRoom(name) })
}

func (h *Hub) DeleteRoom(name string) error {
	return h.change(name, func() error { return h.store.DeleteRoom(name) })
}

func (h *Hub) Reset() error {
	return h.change("*", func() error {
		if err := h.store.Reset(); err != nil {
			return err
		}
		// Who is here stays here.
		for c := range h.clients {
			if c.user.Key != "" {
				if err := h.store.SaveUser(c.user); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Close disconnects everybody. The hub does not use the store afterwards.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for c := range h.clients {
		c.conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseGoingAway, "The server is stopping"), time.Now().Add(100*time.Millisecond))
		delete(h.clients, c)
		close(c.queue)
	}
}
