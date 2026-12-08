// Package state owns the compatible SQLite bootstrap, not feature repositories.
package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"

	"github.com/mattn/go-sqlite3"
)

func init() {
	sql.Register("otto_state_sqlite3", &sqlite3.SQLiteDriver{ConnectHook: func(c *sqlite3.SQLiteConn) error {
		_, err := c.Exec("PRAGMA journal_size_limit=67108864", nil)
		return err
	}})
}

// Store separates read-only WAL snapshots from a bounded writer pool. Callers
// doing read-modify-write operations must use WithWrite, not Reader.Begin.
type Store struct {
	Writer          *sql.DB
	Reader          *sql.DB
	writeAdmission  chan struct{}
	existingLineage ExistingLineage
}

// Open uses exactly the caller's file path; it never discovers a default profile.
func Open(ctx context.Context, path string) (*Store, error) {
	var err error
	if path == "" {
		return nil, errors.New("state: database path is required")
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	// Create with restrictive permissions before SQLite can expose any contents.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		return nil, err
	}
	return openPools(ctx, path, false, bootstrap)
}

func openPools(ctx context.Context, path string, existing bool, prepare func(context.Context, *sql.DB, string) error) (_ *Store, err error) {
	writer, err := sql.Open("otto_state_sqlite3", databaseDSN(path, false, existing))
	if err != nil {
		return nil, err
	}
	writer.SetMaxOpenConns(2)
	writer.SetMaxIdleConns(2)
	defer func() {
		if err != nil {
			writer.Close()
		}
	}()
	if err = writer.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("sqlite connect: %w", err)
	}
	if !existing {
		restrictFiles(path)
	}
	if err = prepare(ctx, writer, path); err != nil {
		return nil, err
	}
	reader, err := sql.Open("otto_state_sqlite3", dsn(path, true))
	if err != nil {
		return nil, err
	}
	reader.SetMaxOpenConns(8)
	reader.SetMaxIdleConns(8)
	restrictFiles(path)
	return &Store{Writer: writer, Reader: reader, writeAdmission: make(chan struct{}, 1)}, nil
}

func dsn(path string, readonly bool) string {
	return databaseDSN(path, readonly, false)
}

func databaseDSN(path string, readonly, existing bool) string {
	u := url.URL{Scheme: "file", Path: path}
	q := url.Values{"_busy_timeout": {"5000"}, "_foreign_keys": {"on"}, "_synchronous": {"NORMAL"}}
	if readonly {
		q.Set("mode", "ro")
		q.Set("_txlock", "deferred")
	} else {
		q.Set("mode", "rwc")
		if existing {
			q.Set("mode", "rw")
		}
		q.Set("_journal_mode", "WAL")
		q.Set("_txlock", "immediate")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func restrictFiles(path string) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, e := os.Stat(path + suffix); e == nil {
			if e := os.Chmod(path+suffix, 0600); e != nil {
				slog.Warn("restrict database file mode", "path", path+suffix, "error", e)
			}
		}
	}
}

func (s *Store) Close() error { return errors.Join(s.Reader.Close(), s.Writer.Close()) }

// WithWrite serializes admission before taking a pool connection. The driver's
// _txlock=immediate makes BeginTx issue BEGIN IMMEDIATE (not a deferred upgrade
// vulnerable to SQLITE_BUSY_SNAPSHOT). Panics and failures always roll back.
func (s *Store) WithWrite(ctx context.Context, fn func(*sql.Tx) error) error {
	if scope := writeScopeFor(ctx, s); scope != nil {
		return scope.transaction(ctx, fn)
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	select {
	case s.writeAdmission <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.writeAdmission }()
	return s.writeTransaction(ctx, fn)
}

// TryWithWrite is for disposable observations only. User/state mutations must
// continue using durable blocking WithWrite. Busy canonical writer admission
// never waits while an observer owns another module's lifecycle lock.
func (s *Store) TryWithWrite(ctx context.Context, fn func(*sql.Tx) error) (bool, error) {
	if e := ctx.Err(); e != nil {
		return false, e
	}
	select {
	case s.writeAdmission <- struct{}{}:
	default:
		return false, nil
	}
	defer func() { <-s.writeAdmission }()
	return true, s.writeTransaction(ctx, fn)
}

func (s *Store) writeTransaction(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, e := s.Writer.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = fn(tx); e != nil {
		return e
	}
	return tx.Commit()
}
