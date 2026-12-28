package db

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 100)...)

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func person(t *testing.T, s *Store, name string) User {
	t.Helper()
	u, err := NewUser(name, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveUser(u); err != nil {
		t.Fatal(err)
	}
	return u
}

func dm(t *testing.T, a, b User) Conv {
	t.Helper()
	c, err := DMConv(a.Key, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func add(t *testing.T, s *Store, c Conv, from User, text string) Message {
	t.Helper()
	m, added, err := s.AddMessage(NewMessage{Conv: c, From: from, Text: text})
	if err != nil || !added {
		t.Fatal(added, err)
	}
	return m
}

func upload(t *testing.T, s *Store, name string, data []byte) File {
	t.Helper()
	f, err := s.SaveUpload(bytes.NewReader(data), name, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func filesOnDisk(t *testing.T, s *Store) int {
	t.Helper()
	entries, err := os.ReadDir(s.uploads)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func texts(list []Message) (out []string) {
	for _, m := range list {
		out = append(out, m.Text)
	}
	return out
}

func roomNames(t *testing.T, s *Store) (out []string) {
	t.Helper()
	rooms, err := s.Rooms("")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rooms {
		out = append(out, r.Name)
	}
	return out
}

func TestPragmas(t *testing.T) {
	s := open(t, t.TempDir())
	// Every connection of the pool needs them.
	for range 3 {
		tx, err := s.sql.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		tx.Rollback()
	}
	for name, want := range map[string]string{"journal_mode": "wal", "busy_timeout": "5000", "synchronous": "1", "foreign_keys": "1"} {
		var got string
		if err := s.sql.QueryRow("PRAGMA " + name).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %s, %v", name, got, err)
		}
	}
}

func TestSuggestColor(t *testing.T) {
	s := open(t, t.TempDir())
	suggest := func() int {
		t.Helper()
		color, err := s.SuggestColor()
		if err != nil || color < 0 || color >= Colors {
			t.Fatal(color, err)
		}
		return color
	}
	join := func(name string, color int) {
		t.Helper()
		u, err := NewUser(name, color)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveUser(u); err != nil {
			t.Fatal(err)
		}
	}
	// Nobody is here yet: any color, not always the same one.
	seen := map[int]bool{}
	for range 200 {
		seen[suggest()] = true
	}
	if len(seen) < 2 {
		t.Fatal("not random", seen)
	}
	// Every round uses each color once.
	for round := range 3 {
		used := map[int]bool{}
		for i := range Colors {
			for range 20 {
				if color := suggest(); used[color] {
					t.Fatalf("round %d: %d is taken, used %v", round, color, used)
				}
			}
			color := suggest()
			used[color] = true
			join(fmt.Sprintf("user %d %d", round, i), color)
		}
	}
	// Somebody changes to another color, which leaves one that fewer people have.
	var old int
	if err := s.sql.QueryRow("SELECT color FROM users WHERE key = 'user 0 0'").Scan(&old); err != nil {
		t.Fatal(err)
	}
	join("user 0 0", (old+1)%Colors)
	for range 20 {
		if color := suggest(); color != old {
			t.Fatalf("got %d, want %d", color, old)
		}
	}
}

func TestRooms(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	if got := roomNames(t, s); !slices.Equal(got, []string{"home", "shopping", "random"}) {
		t.Fatal(got)
	}
	if name, err := s.CreateRoom("  Küche Plan ", "x"); err != nil || name != "küche-plan" {
		t.Fatal(name, err)
	}
	for _, bad := range []string{"", "a/b", "<b>", strings.Repeat("x", 31), "home", "HOME"} {
		if _, err := s.CreateRoom(bad, ""); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, name := range []string{"home", "shopping", "random"} {
		if err := s.DeleteRoom(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteRoom("küche-plan"); err == nil {
		t.Fatal("deleted the last room")
	}
	if err := s.ClearRoom("home"); err == nil {
		t.Fatal("cleared a room that does not exist")
	}
	s.Close()
	// Default rooms come back only when there are none.
	if got := roomNames(t, open(t, dir)); !slices.Equal(got, []string{"küche-plan"}) {
		t.Fatal(got)
	}
}

func TestNames(t *testing.T) {
	if u, err := NewUser("  Jörg   Ä. ", 99); err != nil || u != (User{Key: "jörg ä.", Name: "Jörg Ä."}) {
		t.Fatal(u, err)
	}
	for _, bad := range []string{"", "  ", "a:b", "a\u200bb", "a\u202eb", "a\x00", strings.Repeat("x", 33)} {
		if _, err := NewUser(bad, 0); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestPagination(t *testing.T) {
	s := open(t, t.TempDir())
	alex := person(t, s, "Alex")
	home := RoomConv("home")
	for i := range 120 {
		add(t, s, home, alex, strings.Repeat("x", i+1))
		add(t, s, RoomConv("random"), alex, "elsewhere")
	}
	var before int64
	total := 0
	for page, want := range []int{50, 50, 20} {
		list, more, err := s.Messages(home, Query{Before: before})
		if err != nil || len(list) != want || more != (page < 2) {
			t.Fatal(page, len(list), more, err)
		}
		if !slices.IsSortedFunc(list, func(a, b Message) int { return int(a.ID - b.ID) }) {
			t.Fatal("not sorted")
		}
		total += len(list)
		if want := 120 - total + 1; len(list[0].Text) != want {
			t.Fatalf("page %d starts with message %d, want %d", page, len(list[0].Text), want)
		}
		before = list[0].ID
	}
	if _, _, err := s.Messages(RoomConv("nope"), Query{}); err == nil {
		t.Fatal("read a room that does not exist")
	}
}

func TestSearch(t *testing.T) {
	s := open(t, t.TempDir())
	alex := person(t, s, "Alex")
	home := RoomConv("home")
	add(t, s, home, alex, "Über den Fluss")
	add(t, s, home, alex, "100% sure")
	add(t, s, home, alex, "100 percent")
	add(t, s, RoomConv("random"), alex, "über elsewhere")
	f := upload(t, s, "Mietvertrag.PDF", []byte("%PDF-1.4"))
	if _, _, err := s.AddMessage(NewMessage{Conv: home, From: alex, UploadID: f.ID}); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]int{"über": 1, "ÜBER": 1, "100%": 1, "100": 2, "_": 0, "mietvertrag": 1, " fluss ": 1, "": 4} {
		list, _, err := s.Messages(home, Query{Search: text})
		if err != nil || len(list) != want {
			t.Errorf("%q: got %q, %v", text, texts(list), err)
		}
	}
	if list, more, err := s.Messages(home, Query{Search: "100", Limit: 1}); err != nil || !more || list[0].Text != "100 percent" {
		t.Fatal(texts(list), more, err)
	}
}

func TestDirectMessages(t *testing.T) {
	s := open(t, t.TempDir())
	alex, sam, kim := person(t, s, "Alex"), person(t, s, "Sam"), person(t, s, "Kim")
	if a, b := dm(t, alex, sam).Key(), dm(t, sam, alex).Key(); a != b || a != "dm:alex:sam" {
		t.Fatal(a, b)
	}
	if _, err := DMConv("Alex", "ALEX"); err == nil {
		t.Fatal("alex can message alex")
	}
	secret := add(t, s, dm(t, alex, sam), alex, "secret")
	add(t, s, dm(t, sam, alex), sam, "reply")
	add(t, s, dm(t, kim, alex), kim, "hi")
	if secret.To == nil || secret.To.Name != "Sam" || secret.Room != "" {
		t.Fatalf("%+v", secret)
	}
	if list, _, err := s.Messages(dm(t, sam, alex), Query{}); err != nil || !slices.Equal(texts(list), []string{"secret", "reply"}) {
		t.Fatal(texts(list), err)
	}
	if list, _, _ := s.Messages(dm(t, kim, sam), Query{}); len(list) != 0 {
		t.Fatal(texts(list))
	}
	if _, err := s.Message(secret.ID, kim.Key); !errors.Is(err, ErrNotFound) {
		t.Fatal("kim can read it:", err)
	}
	if _, err := s.React(secret.ID, "👍", kim); !errors.Is(err, ErrNotFound) {
		t.Fatal("kim can react:", err)
	}
	if _, err := s.DeleteMessage(secret.ID, kim.Key); !errors.Is(err, ErrNotFound) {
		t.Fatal("kim can delete it:", err)
	}
	partners, err := s.Partners(alex.Key)
	if err != nil || len(partners) != 2 || partners[0].Name != "Kim" || partners[1].Name != "Sam" || partners[0].Unread != 1 || partners[1].Unread != 1 {
		t.Fatalf("%+v %v", partners, err)
	}
	nobody, _ := DMConv("Alex", "Nobody")
	if _, _, err := s.AddMessage(NewMessage{Conv: nobody, From: alex, Text: "?"}); err == nil {
		t.Fatal("wrote to somebody who does not exist")
	}
}

func TestUnread(t *testing.T) {
	s := open(t, t.TempDir())
	alex := person(t, s, "Alex")
	home := RoomConv("home")
	add(t, s, home, alex, "before Sam was here")
	sam := person(t, s, "Sam")
	unread := func(u User) int {
		rooms, err := s.Rooms(u.Key)
		if err != nil {
			t.Fatal(err)
		}
		return rooms[0].Unread
	}
	if n := unread(sam); n != 0 {
		t.Fatal(n)
	}
	first := add(t, s, home, alex, "one")
	last := add(t, s, home, alex, "two")
	if a, b := unread(sam), unread(alex); a != 2 || b != 0 {
		t.Fatal(a, b)
	}
	for _, step := range []struct {
		id   int64
		want int
	}{{first.ID, 1}, {last.ID, 0}, {first.ID, 0}} {
		if err := s.MarkRead(sam.Key, home, step.id); err != nil {
			t.Fatal(err)
		}
		if n := unread(sam); n != step.want {
			t.Fatalf("read %d: %d unread, want %d", step.id, n, step.want)
		}
	}
	// A wrong ID must not hide later messages.
	if err := s.MarkRead(sam.Key, home, 1<<50); err != nil {
		t.Fatal(err)
	}
	add(t, s, home, alex, "three")
	if n := unread(sam); n != 1 {
		t.Fatal(n)
	}
}

func TestAddMessage(t *testing.T) {
	s := open(t, t.TempDir())
	alex, sam := person(t, s, "Alex"), person(t, s, "Sam")
	home := RoomConv("home")
	for _, bad := range []NewMessage{
		{Conv: home, Text: " \n "}, {Conv: home, Text: strings.Repeat("ä", MaxText+1)},
		{Conv: RoomConv("nope"), Text: "x"}, {Conv: home, Text: "x", UploadID: "nope"},
	} {
		bad.From = alex
		if _, _, err := s.AddMessage(bad); !errors.As(err, new(Error)) {
			t.Errorf("%.20q in %s: %v", bad.Text, bad.Conv.Key(), err)
		}
	}
	add(t, s, home, alex, strings.Repeat("ä", MaxText))
	n := NewMessage{Conv: home, From: alex, Text: "once", CID: "c1"}
	a, added, err := s.AddMessage(n)
	if err != nil || !added {
		t.Fatal(err)
	}
	b, added, err := s.AddMessage(n)
	if err != nil || added || a.ID != b.ID {
		t.Fatal("saved twice", a.ID, b.ID, added, err)
	}
	n.From = sam
	if _, added, err = s.AddMessage(n); err != nil || !added {
		t.Fatal("the CID of one person blocks another", err)
	}
}

func TestReactions(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	alex, sam := person(t, s, "Alex"), person(t, s, "Sam")
	id := add(t, s, RoomConv("home"), alex, "hi").ID
	for _, r := range []struct {
		emoji string
		user  User
	}{{"🎉", sam}, {"👍", sam}, {"👍", alex}, {"❤️", alex}, {"❤️", alex}} {
		if _, err := s.React(id, r.emoji, r.user); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.React(id, "<b>", sam); err == nil {
		t.Fatal("accepted another reaction")
	}
	if _, err := s.React(999, "👍", sam); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	s.Close()
	m, err := open(t, dir).Message(id, alex.Key)
	if err != nil || len(m.Reactions) != 2 {
		t.Fatalf("%+v %v", m.Reactions, err)
	}
	if r := m.Reactions[0]; r.Emoji != "👍" || !slices.Equal(r.Keys, []string{"sam", "alex"}) && !slices.Equal(r.Keys, []string{"alex", "sam"}) {
		t.Fatalf("%+v", r)
	}
	if r := m.Reactions[1]; r.Emoji != "🎉" || !slices.Equal(r.Names, []string{"Sam"}) {
		t.Fatalf("%+v", r)
	}
}

func TestDeletionRemovesFiles(t *testing.T) {
	s := open(t, t.TempDir())
	alex, sam := person(t, s, "Alex"), person(t, s, "Sam")
	share := func(c Conv) Message {
		t.Helper()
		m, _, err := s.AddMessage(NewMessage{Conv: c, From: alex, UploadID: upload(t, s, "a.png", png).ID})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.React(m.ID, "👍", sam); err != nil {
			t.Fatal(err)
		}
		return m
	}
	home, random, direct := RoomConv("home"), RoomConv("random"), dm(t, alex, sam)
	m := share(home)
	if _, err := s.DeleteMessage(m.ID, sam.Key); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatal("sam deleted a message of alex", err)
	}
	if filesOnDisk(t, s) != 1 {
		t.Fatal("the file is gone")
	}
	if _, err := s.DeleteMessage(m.ID, alex.Key); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMessage(m.ID, alex.Key); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if n := filesOnDisk(t, s); n != 0 {
		t.Fatal(n, "files left after deleting a message")
	}
	share(home)
	share(home)
	share(random)
	share(direct)
	rooms, dms, err := s.Stats()
	if err != nil || rooms[0].Messages != 2 || rooms[0].Uploads != 2 || rooms[0].Bytes != int64(2*len(png)) || dms.Messages != 1 || dms.Bytes != int64(len(png)) {
		t.Fatalf("%+v %+v %v", rooms, dms, err)
	}
	if err := s.ClearRoom("home"); err != nil {
		t.Fatal(err)
	}
	if n := filesOnDisk(t, s); n != 2 {
		t.Fatal(n, "files left after clearing a room")
	}
	if err := s.DeleteRoom("random"); err != nil {
		t.Fatal(err)
	}
	if n := filesOnDisk(t, s); n != 1 {
		t.Fatal(n, "files left after deleting a room")
	}
	upload(t, s, "not sent.png", png)
	if _, err := s.CreateRoom("extra", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if n := filesOnDisk(t, s); n != 0 {
		t.Fatal(n, "files left after a reset")
	}
	if got := roomNames(t, s); !slices.Equal(got, []string{"home", "shopping", "random"}) {
		t.Fatal(got)
	}
	for _, table := range []string{"messages", "reactions", "uploads", "users", "reads"} {
		var n int
		if err := s.sql.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s has %d rows, %v", table, n, err)
		}
	}
}

func TestUploads(t *testing.T) {
	s := open(t, t.TempDir())
	for _, c := range []struct {
		name, data, mime, kind, ext string
	}{
		{"a.png", string(png), "image/png", "image", ".png"},
		{"photo.html", "\xff\xd8\xff\xe0 jpeg", "image/jpeg", "image", ".jpg"},
		{"a.gif", "GIF89a....", "image/gif", "image", ".gif"},
		{"a.webp", "RIFF\x10\x00\x00\x00WEBPVP8 ", "image/webp", "image", ".webp"},
		{"a.mp4", "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom", "video/mp4", "video", ".mp4"},
		{"a.webm", "\x1a\x45\xdf\xa3 webm", "video/webm", "video", ".webm"},
		{"a.mp3", "\xff\xfb\x90\x00 frame", "audio/mpeg", "audio", ".mp3"},
		{"a.mp3", "ID3\x03 tag", "audio/mpeg", "audio", ".mp3"},
		{"a.ogg", "OggS\x00 voice", "audio/ogg", "audio", ".ogg"},
		{"a.wav", "RIFF\x10\x00\x00\x00WAVEfmt ", "audio/wav", "audio", ".wav"},
		{"a.svg", "<svg xmlns='http://www.w3.org/2000/svg' onload='alert(1)'/>", octets, "file", ".svg"},
		{"a.png", "<html><script>alert(1)</script>", octets, "file", ".png"},
		{"a.html", "<!doctype html>", octets, "file", ".html"},
		{"a.pdf", "%PDF-1.4", octets, "file", ".pdf"},
		{"noext", "text", octets, "file", ".bin"},
		{"a.p/../h", "text", octets, "file", ".bin"},
	} {
		f := upload(t, s, c.name, []byte(c.data))
		if f.Mime != c.mime || f.Kind != c.kind || filepath.Ext(f.Path) != c.ext || Inline(f.Mime) != (c.kind != "file") {
			t.Errorf("%s: %+v", c.name, f)
		}
		h, _, err := s.OpenUpload(strings.TrimPrefix(f.Path, "uploads/"))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		h.Close()
	}
	for in, want := range map[string]string{
		"../../etc/passwd": "passwd", `C:\fakepath\x.txt`: "x.txt", "": "file", "..": "file", "a\r\nb\x00.txt": "ab.txt",
		"exe\u202efdp.exe": "exefdp.exe", strings.Repeat("ä", 300) + ".jpeg": strings.Repeat("ä", 145) + ".jpeg",
	} {
		if got := cleanFileName(in); got != want {
			t.Errorf("%q: got %q", in, got)
		}
	}
	count := filesOnDisk(t, s)
	if _, err := s.SaveUpload(strings.NewReader("12345"), "a", 4); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	if _, err := s.SaveUpload(strings.NewReader("1234"), "a", 4); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveUpload(strings.NewReader(""), "a", 4); !errors.As(err, new(Error)) {
		t.Fatal(err)
	}
	if n := filesOnDisk(t, s); n != count+1 {
		t.Fatal("rejected uploads left files")
	}
	for _, bad := range []string{"", "..", "../chat.db", "..%2fchat.db", ".secret", strings.Repeat("0", 32) + ".png"} {
		if _, _, err := s.OpenUpload(bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestUploadBelongsToOneMessage(t *testing.T) {
	s := open(t, t.TempDir())
	alex := person(t, s, "Alex")
	f := upload(t, s, "a.png", png)
	n := NewMessage{Conv: RoomConv("home"), From: alex, UploadID: f.ID}
	if m, _, err := s.AddMessage(n); err != nil || m.File == nil || *m.File != f {
		t.Fatalf("%+v %v", m, err)
	}
	if _, _, err := s.AddMessage(n); err == nil {
		t.Fatal("used an upload twice")
	}
}

func TestSweep(t *testing.T) {
	s := open(t, t.TempDir())
	alex := person(t, s, "Alex")
	sent := upload(t, s, "sent.png", png)
	if _, _, err := s.AddMessage(NewMessage{Conv: RoomConv("home"), From: alex, UploadID: sent.ID}); err != nil {
		t.Fatal(err)
	}
	upload(t, s, "forgotten.png", png)
	for _, name := range []string{tempPrefix + "1", strings.Repeat("a", 32) + ".png", "keep me.txt"} {
		if err := os.WriteFile(filepath.Join(s.uploads, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SweepUploads(time.Hour); err != nil || filesOnDisk(t, s) != 5 {
		t.Fatal("deleted recent files", err)
	}
	if err := s.SweepUploads(-time.Second); err != nil {
		t.Fatal(err)
	}
	if n := filesOnDisk(t, s); n != 2 {
		t.Fatal(n, "files, want the sent one and the one that is not ours")
	}
	if h, _, err := s.OpenUpload(strings.TrimPrefix(sent.Path, "uploads/")); err != nil {
		t.Fatal(err)
	} else {
		h.Close()
	}
}

func TestReopenAndCheckpoint(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id := add(t, s, RoomConv("home"), person(t, s, "Alex"), "still here").ID
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, "chat.db-wal")); err == nil && info.Size() > 0 {
		t.Fatal("the write-ahead log is not empty")
	}
	if m, err := open(t, dir).Message(id, "alex"); err != nil || m.Text != "still here" {
		t.Fatal(m, err)
	}
}

func TestOldDatabaseIsSetAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chat.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec("CREATE TABLE message (id INTEGER); CREATE TABLE room (id INTEGER); CREATE TABLE user (id INTEGER); INSERT INTO message VALUES (7)"); err != nil {
		t.Fatal(err)
	}
	old.Close()
	s := open(t, dir)
	if len(roomNames(t, s)) != 3 {
		t.Fatal("no default rooms")
	}
	s.Close()
	open(t, dir) // must not move the new one
	kept, _ := filepath.Glob(filepath.Join(dir, "chat-old-*.db"))
	if len(kept) != 1 {
		t.Fatal(kept)
	}
	old, err = sql.Open("sqlite", kept[0])
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var id int
	if err := old.QueryRow("SELECT id FROM message").Scan(&id); err != nil || id != 7 {
		t.Fatal(id, err)
	}
}

func TestMigrationFromV1(t *testing.T) {
	dir := t.TempDir()
	v1, err := os.ReadFile("testdata/schema-v1.sql")
	if err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, "chat.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(string(v1) + `
		INSERT INTO rooms (name, created_at) VALUES ('garden', 1);
		INSERT INTO users (key, name, color) VALUES ('alex', 'Alex', 3), ('sam', 'Sam', 4);
		INSERT INTO messages (conv, from_key, from_name, to_key, text, search, created_at) VALUES
			('room:garden', 'alex', 'Alex', '', 'Hi', 'hi', 5), ('dm:alex:sam', 'sam', 'Sam', 'alex', 'psst', 'psst', 6);
		INSERT INTO reactions VALUES (1, '👍', 'sam', 'Sam', 7);
		INSERT INTO reads VALUES ('sam', 'room:garden', 1);
		PRAGMA user_version = 1;`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	// The second time there is nothing left to migrate.
	for range 2 {
		s := open(t, dir)
		var version int
		if err := s.sql.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
			t.Fatal(version, err)
		}
		if got := roomNames(t, s); !slices.Equal(got, []string{"garden"}) {
			t.Fatal(got)
		}
		list, _, err := s.Messages(RoomConv("garden"), Query{Search: "HI"})
		if err != nil || len(list) != 1 || list[0].ID != 1 || list[0].Kind != "" || list[0].From != (User{"alex", "Alex", 3}) || len(list[0].Reactions) != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		if p, err := s.Partners("alex"); err != nil || len(p) != 1 || p[0].Unread != 1 {
			t.Fatalf("%+v %v", p, err)
		}
		s.Close()
	}
	s := open(t, dir)
	if notices, err := s.RenameUser("alex", User{"lex", "Lex", 3}); err != nil || len(notices) != 2 {
		t.Fatalf("%+v %v", notices, err)
	}
}

func TestRenameUser(t *testing.T) {
	s := open(t, t.TempDir())
	home, random := RoomConv("home"), RoomConv("random")
	early := add(t, s, home, person(t, s, "Kim"), "before Test was here")
	test, sam, kim := person(t, s, "Test"), person(t, s, "Sam"), person(t, s, "Kim")
	sent, _, err := s.AddMessage(NewMessage{Conv: home, From: test, Text: "mine", CID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	theirs := add(t, s, home, kim, "about something else")
	add(t, s, random, kim, "Test never wrote here")
	toSam := add(t, s, dm(t, test, sam), test, "psst")
	add(t, s, dm(t, sam, test), sam, "what?")
	add(t, s, dm(t, kim, test), kim, "only Kim wrote")
	others := add(t, s, dm(t, kim, sam), kim, "not about Test")
	for _, u := range []User{test, sam} {
		if _, err := s.React(theirs.ID, "👍", u); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []struct {
		user User
		conv Conv
		id   int64
	}{{test, home, theirs.ID}, {test, dm(t, test, sam), toSam.ID}, {sam, dm(t, test, sam), toSam.ID}, {sam, dm(t, kim, sam), others.ID},
		// Somebody read a conversation that was never one. It must not be in the way.
		{User{Key: "zoe"}, home, 1}, {sam, Conv{Me: "sam", Peer: "zoe"}, 1}} {
		if err := s.MarkRead(r.user.Key, r.conv, r.id); err != nil {
			t.Fatal(err)
		}
	}
	unread := func(key string) string {
		t.Helper()
		rooms, err := s.Rooms(key)
		if err != nil {
			t.Fatal(err)
		}
		partners, err := s.Partners(key)
		if err != nil {
			t.Fatal(err)
		}
		out := fmt.Sprint(rooms[0].Unread, rooms[2].Unread)
		for _, p := range partners {
			out += fmt.Sprintf(" %s:%d:%d", p.Name, p.LastID, p.Unread)
		}
		return out
	}
	before := []string{unread("test"), unread("sam"), unread("kim")}

	zoe := User{Key: "zoe", Name: "Zoe", Color: 5} // sorts after "sam", unlike "kim"
	notices, err := s.RenameUser("test", zoe)
	if err != nil {
		t.Fatal(err)
	}

	// The person, with everything they did.
	var joined int64
	if err := s.sql.QueryRow("SELECT joined_id FROM users WHERE key = 'zoe' AND name = 'Zoe' AND color = 5").Scan(&joined); err != nil || joined != early.ID {
		t.Fatal(joined, err)
	}
	for _, query := range []string{
		"SELECT COUNT(*) FROM users WHERE key = 'test'",
		"SELECT COUNT(*) FROM messages WHERE from_key = 'test' OR to_key = 'test' OR from_name = 'Test' OR conv LIKE '%test%'",
		"SELECT COUNT(*) FROM reactions WHERE user_key = 'test' OR user_name = 'Test'",
		"SELECT COUNT(*) FROM reads WHERE user_key = 'test' OR conv LIKE '%test%'",
	} {
		var n int
		if err := s.sql.QueryRow(query).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d, %v", query, n, err)
		}
	}
	if m, err := s.Message(sent.ID, "zoe"); err != nil || m.From != zoe {
		t.Fatalf("%+v %v", m, err)
	}
	if m, err := s.Message(theirs.ID, "zoe"); err != nil || m.From.Name != "Kim" || !slices.Contains(m.Reactions[0].Keys, "zoe") || !slices.Contains(m.Reactions[0].Names, "Zoe") {
		t.Fatalf("%+v %v", m, err)
	}
	if list, _, err := s.Messages(dm(t, sam, zoe), Query{}); err != nil || !slices.Equal(texts(list), []string{"psst", "what?", "Test changed their name to Zoe"}) || *list[1].To != zoe {
		t.Fatal(texts(list), err)
	}
	// Sending again after a lost connection still finds the first one.
	if m, added, err := s.AddMessage(NewMessage{Conv: home, From: zoe, Text: "mine", CID: "c1"}); err != nil || added || m.ID != sent.ID {
		t.Fatal(m.ID, added, err)
	}

	// Nothing became unread or read, for anybody, and no list changed its order.
	for i, key := range []string{"zoe", "sam", "kim"} {
		if got, want := unread(key), strings.ReplaceAll(before[i], "Test", "Zoe"); got != want {
			t.Errorf("%s has %s, want %s", key, got, want)
		}
	}

	// One notice in every conversation Test took part in, and nowhere else.
	var where []string
	for _, m := range notices {
		if m.Kind != KindSystem || m.Text != "Test changed their name to Zoe" || m.At == 0 {
			t.Errorf("%+v", m)
		}
		if m.To == nil {
			where = append(where, m.Room)
			if m.From != (User{}) || !m.VisibleTo("anybody") {
				t.Errorf("%+v", m)
			}
			continue
		}
		where = append(where, "@"+m.To.Key)
		if m.From != zoe || !m.VisibleTo("zoe") || !m.VisibleTo(m.To.Key) || m.VisibleTo("anybody") {
			t.Errorf("%+v", m)
		}
	}
	if !slices.Equal(where, []string{"home", "@sam", "@kim"}) {
		t.Fatal(where)
	}
	for _, m := range notices {
		conv := RoomConv(m.Room)
		if m.To != nil {
			conv = dm(t, *m.To, zoe)
		}
		if list, _, err := s.Messages(conv, Query{Search: "changed"}); err != nil || len(list) != 0 {
			t.Errorf("found %q, %v", texts(list), err)
		}
		if _, err := s.React(m.ID, "👍", zoe); err == nil || errors.Is(err, ErrNotFound) {
			t.Error("reacted to a notice", err)
		}
		if _, err := s.DeleteMessage(m.ID, "zoe"); err == nil || errors.Is(err, ErrNotFound) {
			t.Error("deleted a notice", err)
		}
	}
	// Notices are no participation: the next change adds as many.
	if again, err := s.RenameUser("zoe", User{Key: "test", Name: "Test"}); err != nil || len(again) != 3 || again[0].Text != "Zoe changed their name to Test" {
		t.Fatalf("%+v %v", again, err)
	}
}

func TestRenameUserRejected(t *testing.T) {
	s := open(t, t.TempDir())
	alex, _ := person(t, s, "Alex"), person(t, s, "Sam")
	m := add(t, s, RoomConv("home"), alex, "hi")
	if _, err := s.RenameUser("alex", User{Key: "sam", Name: "SAM"}); err != Error("Someone is already named Sam. Sign out first to switch to that name.") {
		t.Fatal(err)
	}
	if _, err := s.RenameUser("nobody", User{Key: "new", Name: "New"}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	list, _, err := s.Messages(RoomConv("home"), Query{})
	if err != nil || len(list) != 1 || list[0].ID != m.ID || list[0].From != alex {
		t.Fatalf("%+v %v", list, err)
	}
}

// A new color or spelling is no news, but applies to old messages as well.
func TestRenameUserSameKey(t *testing.T) {
	s := open(t, t.TempDir())
	alex, sam := person(t, s, "alex"), person(t, s, "Sam")
	m := add(t, s, dm(t, alex, sam), alex, "hi")
	if _, err := s.React(m.ID, "👍", alex); err != nil {
		t.Fatal(err)
	}
	for _, u := range []User{{"alex", "alex", 6}, {"alex", "Alex", 6}} {
		if notices, err := s.RenameUser("alex", u); err != nil || len(notices) != 0 {
			t.Fatalf("%+v %v", notices, err)
		}
		list, _, err := s.Messages(dm(t, alex, sam), Query{})
		if err != nil || len(list) != 1 || list[0].From != u || list[0].Reactions[0].Names[0] != u.Name {
			t.Fatalf("%+v %v", list, err)
		}
	}
}

func TestSignInKeepsColor(t *testing.T) {
	s := open(t, t.TempDir())
	for _, step := range []struct {
		name  string
		color int
		keep  bool
		want  int
	}{{"Pat", 3, true, 3}, {"pat", 5, true, 3}, {"Pat", 6, false, 6}, {"Pat", 0, true, 6}} {
		u, err := NewUser(step.name, step.color)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := s.SignIn(u, step.keep)
		if err != nil || saved != (User{"pat", step.name, step.want}) {
			t.Fatalf("%+v: %+v %v", step, saved, err)
		}
		var color int
		if err := s.sql.QueryRow("SELECT color FROM users WHERE key = 'pat'").Scan(&color); err != nil || color != step.want {
			t.Fatal(color, err)
		}
	}
}
