package db

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	MaxText  = 4000
	PageSize = 50
	maxPage  = 200
)

// Emojis are the reactions, in the order the client shows them.
var Emojis = []string{"👍", "❤️", "😂", "🎉", "👀", "✅"}

type Reaction struct {
	Emoji string   `json:"emoji"`
	Keys  []string `json:"keys"`
	Names []string `json:"names"`
}

type File struct {
	ID   string `json:"id"`
	Path string `json:"path"` // relative to the base path
	Name string `json:"name"`
	Size int64  `json:"size"`
	Mime string `json:"mime"`
	Kind string `json:"kind"` // image, video, audio or file
}

// KindSystem marks a notice of the server. Nobody can react to it, delete it or
// find it, and it never counts as unread.
const KindSystem = "system"

type Message struct {
	ID        int64      `json:"id"`
	Room      string     `json:"room,omitempty"`
	From      User       `json:"from"`
	To        *User      `json:"to,omitempty"` // set in direct messages
	Text      string     `json:"text"`
	At        int64      `json:"at"` // Unix milliseconds
	CID       string     `json:"cid,omitempty"`
	File      *File      `json:"file,omitempty"`
	Reactions []Reaction `json:"reactions"`
	Kind      string     `json:"kind,omitempty"` // empty or KindSystem
}

// VisibleTo tells whether a person may see the message.
func (m Message) VisibleTo(userKey string) bool {
	return m.To == nil || m.From.Key == userKey || m.To.Key == userKey
}

const selectMessages = `SELECT m.id, m.conv, m.from_key, m.from_name, COALESCE(f.color, 0),
		m.to_key, COALESCE(t.name, m.to_key), COALESCE(t.color, 0), m.text, m.created_at, m.cid, m.kind,
		COALESCE(u.id, ''), COALESCE(u.file, ''), COALESCE(u.name, ''), COALESCE(u.size, 0), COALESCE(u.mime, ''), COALESCE(u.kind, ''),
		(SELECT json_group_array(json_array(emoji, user_key, user_name)) FROM
			(SELECT * FROM reactions WHERE message_id = m.id ORDER BY created_at, user_key))
	FROM messages m
	LEFT JOIN users f ON f.key = m.from_key
	LEFT JOIN users t ON t.key = m.to_key
	LEFT JOIN uploads u ON u.message_id = m.id `

func scanMessage(r *sql.Rows) (m Message, err error) {
	var conv, reactions, file string
	var to User
	var f File
	if err = r.Scan(&m.ID, &conv, &m.From.Key, &m.From.Name, &m.From.Color, &to.Key, &to.Name, &to.Color, &m.Text, &m.At, &m.CID, &m.Kind,
		&f.ID, &file, &f.Name, &f.Size, &f.Mime, &f.Kind, &reactions); err != nil {
		return m, err
	}
	if to.Key != "" {
		m.To = &to
	} else {
		m.Room = strings.TrimPrefix(conv, "room:")
	}
	if f.ID != "" {
		f.Path = "uploads/" + file
		m.File = &f
	}
	var rows [][3]string
	if err = json.Unmarshal([]byte(reactions), &rows); err != nil {
		return m, err
	}
	m.Reactions = []Reaction{}
	for _, row := range rows {
		i := slices.IndexFunc(m.Reactions, func(r Reaction) bool { return r.Emoji == row[0] })
		if i < 0 {
			i = len(m.Reactions)
			m.Reactions = append(m.Reactions, Reaction{Emoji: row[0]})
		}
		m.Reactions[i].Keys = append(m.Reactions[i].Keys, row[1])
		m.Reactions[i].Names = append(m.Reactions[i].Names, row[2])
	}
	slices.SortFunc(m.Reactions, func(a, b Reaction) int {
		return cmp.Compare(slices.Index(Emojis, a.Emoji), slices.Index(Emojis, b.Emoji))
	})
	return m, nil
}

func message(q queryer, where string, args ...any) (Message, error) {
	list, err := collect(q, scanMessage, selectMessages+"WHERE "+where, args...)
	if err != nil {
		return Message{}, err
	}
	if len(list) == 0 {
		return Message{}, ErrNotFound
	}
	return list[0], nil
}

// Message returns one message if the person may see it.
func (s *Store) Message(id int64, userKey string) (Message, error) {
	m, err := message(s.sql, "m.id = ?", id)
	if err == nil && !m.VisibleTo(userKey) {
		return Message{}, ErrNotFound
	}
	return m, err
}

// Query selects a page of a conversation.
type Query struct {
	Before int64  // only messages with a smaller ID, 0 for the latest
	Limit  int    // 0 for PageSize
	Search string // only messages that contain this text
}

// Messages returns the oldest message first, and whether there are older ones.
func (s *Store) Messages(c Conv, q Query) ([]Message, bool, error) {
	if c.Room != "" {
		if err := roomExists(s.sql, c.Room); err != nil {
			return nil, false, err
		}
	}
	if q.Limit <= 0 {
		q.Limit = PageSize
	}
	q.Limit = min(q.Limit, maxPage)
	where, args := "WHERE m.conv = ?", []any{c.Key()}
	if q.Before > 0 {
		where, args = where+" AND m.id < ?", append(args, q.Before)
	}
	if text := strings.ToLower(strings.TrimSpace(q.Search)); text != "" {
		// SQLite's LIKE only folds ASCII letters.
		where, args = where+" AND m.kind = '' AND instr(m.search, ?) > 0", append(args, text)
	}
	list, err := collect(s.sql, scanMessage, selectMessages+where+" ORDER BY m.id DESC LIMIT ?", append(args, q.Limit+1)...)
	if err != nil {
		return nil, false, err
	}
	more := len(list) > q.Limit
	if more {
		list = list[:q.Limit]
	}
	slices.Reverse(list)
	return list, more, nil
}

type NewMessage struct {
	Conv     Conv
	From     User
	Text     string
	UploadID string
	CID      string
}

// AddMessage saves a message. If one with the same CID exists, it returns that
// one with added false.
func (s *Store) AddMessage(n NewMessage) (m Message, added bool, err error) {
	n.Text = strings.TrimSpace(strings.ReplaceAll(n.Text, "\x00", ""))
	if n.Text == "" && n.UploadID == "" {
		return m, false, Error("The message is empty.")
	}
	if utf8.RuneCountInString(n.Text) > MaxText {
		return m, false, Error("The message is too long.")
	}
	if len(n.CID) > 64 {
		return m, false, Error("Invalid message ID.")
	}
	err = s.tx(func(tx *sql.Tx) error {
		if n.CID != "" {
			if m, err = message(tx, "m.from_key = ? AND m.cid = ?", n.From.Key, n.CID); !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		if n.Conv.Room != "" {
			if err := roomExists(tx, n.Conv.Room); err != nil {
				return err
			}
		} else {
			var known int
			if err := tx.QueryRow("SELECT COUNT(*) FROM users WHERE key = ?", n.Conv.Peer).Scan(&known); err != nil {
				return err
			}
			if known == 0 {
				return Error("Nobody with this name has used the chat yet.")
			}
		}
		search := n.Text
		if n.UploadID != "" {
			var name string
			err := tx.QueryRow("SELECT name FROM uploads WHERE id = ? AND message_id IS NULL", n.UploadID).Scan(&name)
			if errors.Is(err, sql.ErrNoRows) {
				return Error("The uploaded file is no longer available. Please add it again.")
			}
			if err != nil {
				return err
			}
			search += "\n" + name
		}
		result, err := tx.Exec(`INSERT INTO messages (conv, from_key, from_name, to_key, text, search, cid, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			n.Conv.Key(), n.From.Key, n.From.Name, n.Conv.Peer, n.Text, strings.ToLower(search), n.CID, now())
		if err != nil {
			return err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return err
		}
		if n.UploadID != "" {
			if _, err := tx.Exec("UPDATE uploads SET message_id = ? WHERE id = ?", id, n.UploadID); err != nil {
				return err
			}
		}
		added = true
		m, err = message(tx, "m.id = ?", id)
		return err
	})
	return m, added && err == nil, err
}

// React adds the reaction of a person, or removes it if it is there.
func (s *Store) React(id int64, emoji string, u User) (m Message, err error) {
	if !slices.Contains(Emojis, emoji) {
		return m, Error("Unknown reaction.")
	}
	err = s.tx(func(tx *sql.Tx) error {
		if m, err = message(tx, "m.id = ?", id); err != nil {
			return err
		}
		if !m.VisibleTo(u.Key) {
			return ErrNotFound
		}
		if m.Kind != "" {
			return Error("You cannot react to a notice.")
		}
		result, err := tx.Exec("DELETE FROM reactions WHERE message_id = ? AND emoji = ? AND user_key = ?", id, emoji, u.Key)
		if err != nil {
			return err
		}
		if removed, err := result.RowsAffected(); err != nil {
			return err
		} else if removed == 0 {
			if _, err := tx.Exec("INSERT INTO reactions (message_id, emoji, user_key, user_name, created_at) VALUES (?, ?, ?, ?, ?)",
				id, emoji, u.Key, u.Name, now()); err != nil {
				return err
			}
		}
		m, err = message(tx, "m.id = ?", id)
		return err
	})
	return m, err
}

// DeleteMessage deletes a person's own message and returns it.
func (s *Store) DeleteMessage(id int64, userKey string) (m Message, err error) {
	return m, s.deleteMessages("id = ?", []any{id}, func(tx *sql.Tx) error {
		if m, err = message(tx, "m.id = ?", id); err != nil {
			return err
		}
		if !m.VisibleTo(userKey) {
			return ErrNotFound
		}
		if m.Kind != "" {
			return Error("Notices cannot be deleted.")
		}
		if m.From.Key != userKey {
			return Error("You can only delete your own messages.")
		}
		return nil
	})
}

// deleteMessages deletes the messages that match, with their reactions and
// files. The check runs first in the same transaction and can stop it.
func (s *Store) deleteMessages(where string, args []any, check func(*sql.Tx) error) error {
	var files []string
	err := s.tx(func(tx *sql.Tx) (err error) {
		if err = check(tx); err != nil {
			return err
		}
		files, err = collect(tx, scanString, "SELECT file FROM uploads WHERE message_id IN (SELECT id FROM messages WHERE "+where+")", args...)
		if err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM messages WHERE "+where, args...)
		return err
	})
	if err == nil {
		s.removeFiles(files)
	}
	return err
}

func scanString(r *sql.Rows) (v string, err error) { return v, r.Scan(&v) }
