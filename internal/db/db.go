// Package db stores the chat in SQLite and the uploaded files next to it.
package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

const schemaVersion = 2

// Error is a message for the user, not a fault of the server.
type Error string

func (e Error) Error() string { return string(e) }

const (
	ErrNotFound = Error("This no longer exists.")
	ErrTooLarge = Error("This file is too large.")
)

type Store struct {
	sql     *sql.DB
	uploads string
}

// queryer is a database or a transaction.
type queryer interface {
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

// Open opens dir/chat.db and creates whatever is missing.
func Open(dir string) (*Store, error) {
	s := &Store{uploads: filepath.Join(dir, "uploads")}
	if err := os.MkdirAll(s.uploads, 0o775); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "chat.db")
	if err := setAsideOld(path); err != nil {
		return nil, fmt.Errorf("cannot move the old database aside: %w", err)
	}
	var err error
	// Take the write lock when a transaction starts. One that reads first would
	// otherwise fail instead of wait when another one writes.
	s.sql, err = sql.Open("sqlite", path+"?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)")
	if err != nil {
		return nil, err
	}
	s.sql.SetMaxOpenConns(4)
	s.sql.SetMaxIdleConns(4)
	err = s.tx(func(tx *sql.Tx) error {
		var version, rooms int
		if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if version > schemaVersion {
			return fmt.Errorf("chat.db was written by a newer version (schema %d)", version)
		}
		if version == 1 {
			if _, err := tx.Exec("ALTER TABLE messages ADD COLUMN kind TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(schema + fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion)); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT COUNT(*) FROM rooms").Scan(&rooms); err != nil || rooms > 0 {
			return err
		}
		return seedRooms(tx)
	})
	if err != nil {
		s.sql.Close()
		return nil, err
	}
	return s, nil
}

// setAsideOld renames a chat.db of the former Python app, which used the same
// file name with other tables.
func setAsideOld(path string) error {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	old, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	var tables int
	// The former app never set user_version.
	err = old.QueryRow(`SELECT COUNT(*) FROM sqlite_master, pragma_user_version
		WHERE user_version = 0 AND type = 'table' AND name IN ('message', 'room')`).Scan(&tables)
	// Closing also removes a journal that belongs to the file.
	if err = errors.Join(err, old.Close()); err != nil || tables < 2 {
		return err
	}
	target := strings.TrimSuffix(path, ".db") + "-old-" + time.Now().Format("20060102-150405") + ".db"
	slog.Warn("chat.db is from the former Python version. Starting with a new one", "old", target)
	return os.Rename(path, target)
}

// Close moves the write-ahead log into chat.db, so that the file is complete by
// itself, and closes it.
func (s *Store) Close() error {
	_, err := s.sql.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return errors.Join(err, s.sql.Close())
}

func (s *Store) Ping(ctx context.Context) error {
	var n int
	return s.sql.QueryRowContext(ctx, "SELECT 1 FROM rooms LIMIT 1").Scan(&n)
}

func (s *Store) tx(fn func(*sql.Tx) error) error {
	tx, err := s.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func collect[T any](q queryer, scan func(*sql.Rows) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []T{} // never null in JSON
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, v)
	}
	return list, rows.Err()
}

func now() int64 { return time.Now().UnixMilli() }

func randomID() string {
	b := make([]byte, 16)
	rand.Read(b) // never fails
	return hex.EncodeToString(b)
}
