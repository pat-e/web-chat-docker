package db

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	tempPrefix = ".incoming-"
	octets     = "application/octet-stream"
)

var (
	uploadFile = regexp.MustCompile(`^[0-9a-f]{32}\.[a-z0-9]{1,10}$`)
	extension  = regexp.MustCompile(`^\.[a-z0-9]{1,10}$`)
)

// These types cannot run scripts, so a browser may show them. The content
// decides the type, never the name alone. All other files are downloads.
var inlineTypes = map[string]struct{ ext, kind string }{
	"image/jpeg": {".jpg", "image"},
	"image/png":  {".png", "image"},
	"image/gif":  {".gif", "image"},
	"image/webp": {".webp", "image"},
	"video/mp4":  {".mp4", "video"},
	"video/webm": {".webm", "video"},
	"audio/mpeg": {".mp3", "audio"},
	"audio/ogg":  {".ogg", "audio"},
	"audio/wav":  {".wav", "audio"},
}

// Inline tells whether a browser may show a file of this type.
func Inline(mime string) bool { _, ok := inlineTypes[mime]; return ok }

func classify(head []byte, name string) (mime, ext, kind string) {
	ext = strings.ToLower(filepath.Ext(name))
	mime = http.DetectContentType(head)
	switch {
	case mime == "audio/wave":
		mime = "audio/wav"
	case mime == "application/ogg" && slices.Contains([]string{".ogg", ".oga", ".opus"}, ext):
		mime = "audio/ogg"
	case mime == octets && ext == ".mp3" && len(head) > 1 && head[0] == 0xff && head[1]&0xe0 == 0xe0:
		mime = "audio/mpeg" // no ID3 tag
	}
	if t, ok := inlineTypes[mime]; ok {
		return mime, t.ext, t.kind
	}
	if !extension.MatchString(ext) {
		ext = ".bin"
	}
	return octets, ext, "file"
}

func cleanFileName(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	// Drop control characters and the ones that reverse the text direction.
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.In(r, unicode.Cc, unicode.Cf) {
			return -1
		}
		return r
	}, name))
	if runes := []rune(name); len(runes) > 150 {
		ext := []rune(filepath.Ext(name))
		if len(ext) > 11 {
			ext = nil
		}
		name = string(runes[:150-len(ext)]) + string(ext)
	}
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	return name
}

// SaveUpload stores a file of up to limit bytes. It is deleted after a while
// unless a message uses it.
func (s *Store) SaveUpload(r io.Reader, name string, limit int64) (File, error) {
	temp, err := os.CreateTemp(s.uploads, tempPrefix)
	if err != nil {
		return File{}, err
	}
	defer os.Remove(temp.Name()) // gone after a successful rename
	defer temp.Close()
	head := make([]byte, 512)
	n, err := io.ReadFull(r, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return File{}, err
	}
	head = head[:n]
	size, err := io.Copy(temp, io.LimitReader(io.MultiReader(bytes.NewReader(head), r), limit+1))
	if err != nil {
		return File{}, err
	}
	if size > limit {
		return File{}, ErrTooLarge
	}
	if size == 0 {
		return File{}, Error("This file is empty.")
	}
	f := File{ID: randomID(), Name: cleanFileName(name), Size: size}
	var ext string
	f.Mime, ext, f.Kind = classify(head, f.Name)
	file := f.ID + ext
	f.Path = "uploads/" + file
	// CreateTemp ignores the umask and uses 0600.
	if err = errors.Join(temp.Chmod(0o640), temp.Close()); err != nil {
		return File{}, err
	}
	path := filepath.Join(s.uploads, file)
	if err = os.Rename(temp.Name(), path); err != nil {
		return File{}, err
	}
	if _, err = s.sql.Exec("INSERT INTO uploads (id, file, name, size, mime, kind, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		f.ID, file, f.Name, f.Size, f.Mime, f.Kind, now()); err != nil {
		os.Remove(path)
		return File{}, err
	}
	return f, nil
}

// OpenUpload opens a stored file by its name on disk.
func (s *Store) OpenUpload(file string) (*os.File, File, error) {
	var f File
	if !uploadFile.MatchString(file) {
		return nil, f, ErrNotFound
	}
	err := s.sql.QueryRow("SELECT id, name, size, mime, kind FROM uploads WHERE file = ?", file).Scan(&f.ID, &f.Name, &f.Size, &f.Mime, &f.Kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, f, ErrNotFound
	}
	if err != nil {
		return nil, f, err
	}
	h, err := os.Open(filepath.Join(s.uploads, file))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, f, ErrNotFound
	}
	return h, f, err
}

func (s *Store) removeFiles(files []string) {
	for _, file := range files {
		if err := os.Remove(filepath.Join(s.uploads, file)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("Cannot delete an uploaded file", "file", file, "error", err)
		}
	}
}

// SweepUploads deletes files older than age that no message uses: uploads that
// were never sent, and leftovers of a crash.
func (s *Store) SweepUploads(age time.Duration) error {
	limit := time.Now().Add(-age)
	files, err := collect(s.sql, scanString, "DELETE FROM uploads WHERE message_id IS NULL AND created_at <= ? RETURNING file", limit.UnixMilli())
	if err != nil {
		return err
	}
	s.removeFiles(files)
	entries, err := os.ReadDir(s.uploads)
	if err != nil {
		return err
	}
	known, err := collect(s.sql, scanString, "SELECT file FROM uploads")
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(known))
	for _, file := range known {
		keep[file] = true
	}
	files = nil
	for _, e := range entries {
		// Leave files alone that this app did not create.
		if keep[e.Name()] || !uploadFile.MatchString(e.Name()) && !strings.HasPrefix(e.Name(), tempPrefix) {
			continue
		}
		if info, err := e.Info(); err == nil && !info.ModTime().After(limit) {
			files = append(files, e.Name())
		}
	}
	s.removeFiles(files)
	return nil
}
