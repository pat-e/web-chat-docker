package db

import (
	"database/sql"
	"errors"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxName = 32
	// Colors is the number of avatar colors in the style sheet.
	Colors = 8
)

type User struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Color int    `json:"color"`
}

// NewUser checks a name that somebody entered.
func NewUser(name string, color int) (User, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return User{}, Error("Please enter a name.")
	}
	if utf8.RuneCountInString(name) > MaxName {
		return User{}, Error("This name is too long.")
	}
	// The colon separates names in conversation keys. Invisible characters would
	// make two names look the same.
	if strings.ContainsFunc(name, func(r rune) bool { return r == ':' || r == utf8.RuneError || !unicode.IsPrint(r) }) {
		return User{}, Error("This name contains characters that are not allowed.")
	}
	if color < 0 || color >= Colors {
		color = 0
	}
	return User{Key: strings.ToLower(name), Name: name, Color: color}, nil
}

// SaveUser remembers a person, or their new color or spelling.
func (s *Store) SaveUser(u User) error {
	_, err := s.SignIn(u, false)
	return err
}

// SignIn is SaveUser, but with keepColor a person who is already known keeps
// the color they have. It returns the person as saved.
func (s *Store) SignIn(u User, keepColor bool) (User, error) {
	err := s.sql.QueryRow(`INSERT INTO users (key, name, color, joined_id)
		VALUES (?1, ?2, ?3, (SELECT COALESCE(MAX(id), 0) FROM messages))
		ON CONFLICT (key) DO UPDATE SET name = excluded.name, color = CASE WHEN ?4 THEN color ELSE excluded.color END
		RETURNING color`, u.Key, u.Name, u.Color, keepColor).Scan(&u.Color)
	return u, err
}

// RenameUser gives a person a new name, color or both, also in everything they
// wrote before. Unless only the color or the spelling changed, it adds a notice
// to each of their conversations and returns these messages.
func (s *Store) RenameUser(oldKey string, u User) (notices []Message, err error) {
	err = s.tx(func(tx *sql.Tx) error {
		var oldName string
		err := tx.QueryRow("SELECT name FROM users WHERE key = ?", oldKey).Scan(&oldName)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if u.Key != oldKey {
			var taken string
			err := tx.QueryRow("SELECT name FROM users WHERE key = ?", u.Key).Scan(&taken)
			if err == nil {
				return Error("Someone is already named " + taken + ". Sign out first to switch to that name.")
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		for _, change := range []struct {
			query string
			args  []any
		}{
			{"UPDATE users SET key = ?, name = ?, color = ? WHERE key = ?", []any{u.Key, u.Name, u.Color, oldKey}},
			{"UPDATE messages SET from_key = ?, from_name = ? WHERE from_key = ?", []any{u.Key, u.Name, oldKey}},
			{"UPDATE reactions SET user_key = ?, user_name = ? WHERE user_key = ?", []any{u.Key, u.Name, oldKey}},
		} {
			if _, err := tx.Exec(change.query, change.args...); err != nil {
				return err
			}
		}
		if u.Key == oldKey {
			return nil
		}
		if err := moveKey(tx, oldKey, u.Key); err != nil {
			return err
		}
		notices, err = addNotices(tx, u, oldName+" changed their name to "+u.Name)
		return err
	})
	if err != nil {
		return nil, err
	}
	return notices, nil
}

// moveKey changes the key of a person where it addresses conversations.
func moveKey(tx *sql.Tx, oldKey, newKey string) error {
	if _, err := tx.Exec("UPDATE messages SET to_key = ? WHERE to_key = ?", newKey, oldKey); err != nil {
		return err
	}
	// Nobody has the new key, so a row that is in the way is a leftover.
	if _, err := tx.Exec("UPDATE OR REPLACE reads SET user_key = ? WHERE user_key = ?", newKey, oldKey); err != nil {
		return err
	}
	convs, err := collect(tx, scanString, `SELECT conv FROM messages WHERE to_key <> '' AND (from_key = ?1 OR to_key = ?1)
		UNION SELECT conv FROM reads WHERE conv LIKE 'dm:%'`, newKey)
	if err != nil {
		return err
	}
	for _, conv := range convs {
		// Names contain no colon.
		peer, other, _ := strings.Cut(strings.TrimPrefix(conv, "dm:"), ":")
		if peer == oldKey {
			peer = other
		} else if other != oldKey {
			continue // the watermark of two other people
		}
		moved := Conv{Me: newKey, Peer: peer}.Key()
		if _, err := tx.Exec("UPDATE messages SET conv = ? WHERE conv = ?", moved, conv); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE OR REPLACE reads SET conv = ? WHERE conv = ?", moved, conv); err != nil {
			return err
		}
	}
	return nil
}

// addNotices tells every conversation in which a person took part something
// about them.
func addNotices(tx *sql.Tx, u User, text string) ([]Message, error) {
	type place struct{ conv, peer string }
	places, err := collect(tx, func(r *sql.Rows) (p place, err error) { return p, r.Scan(&p.conv, &p.peer) },
		`SELECT conv, MAX(CASE WHEN to_key = ?1 THEN from_key ELSE to_key END) FROM messages
		WHERE kind = '' AND (from_key = ?1 OR to_key = ?1) GROUP BY conv ORDER BY MAX(id)`, u.Key)
	if err != nil {
		return nil, err
	}
	var notices []Message
	for _, p := range places {
		// In a direct conversation the two people decide who may see it. In a
		// room nobody is the author.
		var from User
		if p.peer != "" {
			from = u
		}
		result, err := tx.Exec(`INSERT INTO messages (conv, from_key, from_name, to_key, text, search, created_at, kind)
			VALUES (?, ?, ?, ?, ?, '', ?, ?)`, p.conv, from.Key, from.Name, p.peer, text, now(), KindSystem)
		if err != nil {
			return nil, err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return nil, err
		}
		m, err := message(tx, "m.id = ?", id)
		if err != nil {
			return nil, err
		}
		notices = append(notices, m)
	}
	return notices, nil
}

// SuggestColor picks one of the colors that the fewest people have, so that
// newcomers look different from everybody else while there are colors left.
func (s *Store) SuggestColor() (int, error) {
	used, err := collect(s.sql, func(r *sql.Rows) (color int, err error) {
		return color, r.Scan(&color)
	}, "SELECT color FROM users")
	if err != nil {
		return 0, err
	}
	var counts [Colors]int
	for _, color := range used {
		if color >= 0 && color < Colors {
			counts[color]++
		}
	}
	fewest := slices.Min(counts[:])
	var free []int
	for color, n := range counts {
		if n == fewest {
			free = append(free, color)
		}
	}
	return free[rand.IntN(len(free))], nil
}

// Conv is one conversation: a room, or two people.
type Conv struct {
	Room string
	// The two people, by key. Both are empty for a room.
	Me, Peer string
}

func RoomConv(name string) Conv { return Conv{Room: name} }

// DMConv is the conversation of me with the person called peer.
func DMConv(me, peer string) (Conv, error) {
	a, err := NewUser(me, 0)
	if err != nil {
		return Conv{}, err
	}
	b, err := NewUser(peer, 0)
	if err != nil {
		return Conv{}, err
	}
	if a.Key == b.Key {
		return Conv{}, Error("You cannot message yourself.")
	}
	return Conv{Me: a.Key, Peer: b.Key}, nil
}

// Key is the same for both people.
func (c Conv) Key() string {
	if c.Room != "" {
		return "room:" + c.Room
	}
	return "dm:" + min(c.Me, c.Peer) + ":" + max(c.Me, c.Peer)
}

type Room struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Unread      int    `json:"unread"`
}

var roomName = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,30}$`)

var defaultRooms = []Room{
	{Name: "home", Description: "Household chat"},
	{Name: "shopping", Description: "Groceries & errands"},
	{Name: "random", Description: "Links, photos & random stuff"},
}

func addRoom(q queryer, name, description string) error {
	_, err := q.Exec("INSERT INTO rooms (name, description, created_at) VALUES (?, ?, ?)", name, description, now())
	return err
}

func seedRooms(q queryer) error {
	for _, r := range defaultRooms {
		if err := addRoom(q, r.Name, r.Description); err != nil {
			return err
		}
	}
	return nil
}

// Rooms lists the rooms with the unread messages of a person. The key may be
// empty.
func (s *Store) Rooms(userKey string) ([]Room, error) {
	return collect(s.sql, func(r *sql.Rows) (v Room, err error) {
		return v, r.Scan(&v.Name, &v.Description, &v.Unread)
	}, `SELECT name, description, (
			SELECT COUNT(*) FROM messages m
			WHERE m.conv = 'room:' || rooms.name AND m.kind = '' AND m.from_key <> ?1 AND m.id > COALESCE(
				(SELECT last_id FROM reads WHERE user_key = ?1 AND conv = 'room:' || rooms.name),
				(SELECT joined_id FROM users WHERE key = ?1), 0))
		FROM rooms ORDER BY id`, userKey)
}

func roomExists(q queryer, name string) error {
	var n int
	err := q.QueryRow("SELECT 1 FROM rooms WHERE name = ?", name).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return Error("This room no longer exists.")
	}
	return err
}

// CreateRoom returns the name as it was saved.
func (s *Store) CreateRoom(name, description string) (string, error) {
	name = strings.ToLower(strings.Join(strings.Fields(name), "-"))
	if !roomName.MatchString(name) {
		return "", Error("Room names may use letters, numbers, - and _, up to 30 characters.")
	}
	description = strings.Join(strings.Fields(description), " ")
	if utf8.RuneCountInString(description) > 200 {
		return "", Error("The description is longer than 200 characters.")
	}
	return name, s.tx(func(tx *sql.Tx) error {
		if roomExists(tx, name) == nil {
			return Error("This room already exists.")
		}
		return addRoom(tx, name, description)
	})
}

// ClearRoom deletes the messages of a room and their files.
func (s *Store) ClearRoom(name string) error {
	return s.deleteMessages("conv = ?", []any{"room:" + name}, func(tx *sql.Tx) error { return roomExists(tx, name) })
}

func (s *Store) DeleteRoom(name string) error {
	conv := "room:" + name
	return s.deleteMessages("conv = ?", []any{conv}, func(tx *sql.Tx) error {
		if err := roomExists(tx, name); err != nil {
			return err
		}
		var rooms int
		if err := tx.QueryRow("SELECT COUNT(*) FROM rooms").Scan(&rooms); err != nil {
			return err
		}
		if rooms < 2 {
			return Error("The last room cannot be deleted.")
		}
		if _, err := tx.Exec("DELETE FROM reads WHERE conv = ?", conv); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM rooms WHERE name = ?", name)
		return err
	})
}

// Reset deletes everything and creates the default rooms again.
func (s *Store) Reset() error {
	if err := s.deleteMessages("1", nil, func(tx *sql.Tx) error {
		for _, table := range []string{"reads", "users", "rooms"} {
			if _, err := tx.Exec("DELETE FROM " + table); err != nil {
				return err
			}
		}
		return seedRooms(tx)
	}); err != nil {
		return err
	}
	// Files that were uploaded but not sent.
	return s.SweepUploads(0)
}

// Partner is somebody a person has direct messages with.
type Partner struct {
	User
	Unread int   `json:"unread"`
	LastID int64 `json:"lastId"`
}

// Partners lists the most recent conversation first. Notices do not count.
func (s *Store) Partners(userKey string) ([]Partner, error) {
	return collect(s.sql, func(r *sql.Rows) (v Partner, err error) {
		return v, r.Scan(&v.Key, &v.Name, &v.Color, &v.LastID, &v.Unread)
	}, `SELECT d.peer, COALESCE(u.name, d.peer), COALESCE(u.color, 0), d.last, d.unread FROM (
			SELECT CASE m.from_key WHEN ?1 THEN m.to_key ELSE m.from_key END AS peer,
				MAX(m.id) AS last, SUM(m.to_key = ?1 AND m.id > COALESCE(r.last_id, 0)) AS unread
			FROM messages m LEFT JOIN reads r ON r.user_key = ?1 AND r.conv = m.conv
			WHERE m.to_key <> '' AND m.kind = '' AND (m.from_key = ?1 OR m.to_key = ?1)
			GROUP BY m.conv
		) d LEFT JOIN users u ON u.key = d.peer ORDER BY d.last DESC`, userKey)
}

// MarkRead remembers the last message a person has seen. It never goes back.
func (s *Store) MarkRead(userKey string, c Conv, id int64) error {
	_, err := s.sql.Exec(`INSERT INTO reads (user_key, conv, last_id)
		VALUES (?, ?, MIN(?, (SELECT COALESCE(MAX(id), 0) FROM messages)))
		ON CONFLICT (user_key, conv) DO UPDATE SET last_id = MAX(last_id, excluded.last_id)`, userKey, c.Key(), id)
	return err
}

// RoomStats is what the admin page shows about a room.
type RoomStats struct {
	Name, Description string
	Messages, Uploads int
	Bytes             int64
}

// Stats returns the rooms, and all direct messages together.
func (s *Store) Stats() (rooms []RoomStats, dms RoomStats, err error) {
	rooms, err = collect(s.sql, func(r *sql.Rows) (v RoomStats, err error) {
		return v, r.Scan(&v.Name, &v.Description, &v.Messages, &v.Uploads, &v.Bytes)
	}, `SELECT r.name, r.description, COUNT(m.id), COUNT(u.id), COALESCE(SUM(u.size), 0)
		FROM rooms r LEFT JOIN messages m ON m.conv = 'room:' || r.name
		LEFT JOIN uploads u ON u.message_id = m.id GROUP BY r.id ORDER BY r.id`)
	if err != nil {
		return nil, dms, err
	}
	err = s.sql.QueryRow(`SELECT COUNT(*), COUNT(u.id), COALESCE(SUM(u.size), 0)
		FROM messages m LEFT JOIN uploads u ON u.message_id = m.id WHERE m.to_key <> ''`).Scan(&dms.Messages, &dms.Uploads, &dms.Bytes)
	return rooms, dms, err
}
