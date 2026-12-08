package testfixture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Source196Registry preserves the independent source baseline and its one
// frozen append. It never follows the host's current migration registry.
func Source196Registry(stateRoot string) (map[string]any, error) {
	raw, err := os.ReadFile(filepath.Join(stateRoot, "testdata/baseline-02a64019-migrations.json"))
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(raw)
	if hex.EncodeToString(digest[:]) != "605454328d1d403b79e2b3c441c8baf2669650835e496bdb07d37f401080d7f9" {
		return nil, errors.New("testfixture: independent source baseline changed")
	}
	var registry map[string]any
	if err := json.Unmarshal(raw, &registry); err != nil {
		return nil, err
	}
	body, err := os.ReadFile(filepath.Join(stateRoot, "migrations/0196_swarm_scope_prompt_editor.sql"))
	if err != nil {
		return nil, err
	}
	sum := sha512.Sum384(body)
	if hex.EncodeToString(sum[:]) != "44c933d81fe3e734599d23f160fb413cabef57589b221e98e561f658cb1bd83528a43c4446d44e0b7510800332b30257" {
		return nil, errors.New("testfixture: frozen source196 append changed")
	}
	entries, ok := registry["migrations"].([]any)
	if !ok || len(entries) != 194 {
		return nil, errors.New("testfixture: invalid source baseline inventory")
	}
	registry["migration_count"] = 195
	registry["migrations"] = append(entries, map[string]any{"version": 196, "file": "0196_swarm_scope_prompt_editor.sql", "sha384": hex.EncodeToString(sum[:])})
	return registry, nil
}

type source196Migration struct {
	Version int64  `json:"version"`
	File    string `json:"file"`
	SHA384  string `json:"sha384"`
}

func source196Entries(registry map[string]any) ([]source196Migration, error) {
	raw, err := json.Marshal(registry)
	if err != nil {
		return nil, err
	}
	var value struct {
		Count   int                  `json:"migration_count"`
		Entries []source196Migration `json:"migrations"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	if value.Count != 195 || len(value.Entries) != 195 {
		return nil, errors.New("testfixture: source196 requires195 immutable entries")
	}
	var previous int64
	for _, entry := range value.Entries {
		if entry.Version <= previous || entry.Version == 57 || filepath.Base(entry.File) != entry.File || !strings.HasSuffix(entry.File, ".sql") || len(entry.SHA384) != 96 {
			return nil, errors.New("testfixture: invalid source196 entry")
		}
		previous = entry.Version
	}
	if previous != 196 {
		return nil, errors.New("testfixture: source196 boundary changed")
	}
	return value.Entries, nil
}

// CreateSource196 is the shared historical SQLx fixture builder. Only explicit
// disposable database paths are accepted; no current state.Open is called.
func CreateSource196(ctx context.Context, stateRoot, path string, registry map[string]any) (_ *sql.DB, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	expected, err := Source196Registry(stateRoot)
	if err != nil {
		return nil, err
	}
	a, _ := json.Marshal(expected)
	b, _ := json.Marshal(registry)
	if !bytes.Equal(a, b) {
		return nil, errors.New("testfixture: selected source registry differs from independent pin")
	}
	entries, err := source196Entries(registry)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = file.Close(); err != nil {
		return nil, err
	}
	db, err := OpenSource196(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = db.Close()
		}
	}()
	if _, err = db.ExecContext(ctx, `CREATE TABLE _sqlx_migrations (
 version BIGINT PRIMARY KEY,
 description TEXT NOT NULL,
 installed_on TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
 success BOOLEAN NOT NULL,
 checksum BLOB NOT NULL,
 execution_time BIGINT NOT NULL
)`); err != nil {
		return nil, err
	}
	for _, entry := range entries {
		body, readErr := os.ReadFile(filepath.Join(stateRoot, "migrations", entry.File))
		if readErr != nil {
			return nil, readErr
		}
		sum := sha512.Sum384(body)
		if hex.EncodeToString(sum[:]) != entry.SHA384 {
			return nil, fmt.Errorf("testfixture: frozen migration checksum changed: %s", entry.File)
		}
		parts := strings.SplitN(strings.TrimSuffix(entry.File, ".sql"), "_", 2)
		if len(parts) != 2 {
			return nil, errors.New("testfixture: invalid migration filename")
		}
		tx, beginErr := db.BeginTx(ctx, nil)
		if beginErr != nil {
			return nil, beginErr
		}
		_, execErr := tx.ExecContext(ctx, string(body))
		if execErr == nil {
			_, execErr = tx.ExecContext(ctx, `INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time) VALUES(?,?,1,?,0)`, entry.Version, strings.ReplaceAll(parts[1], "_", " "), sum[:])
		}
		if execErr != nil {
			_ = tx.Rollback()
			return nil, execErr
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
	}
	if err = ValidateSource196(ctx, db, registry); err != nil {
		return nil, err
	}
	return db, nil
}

// OpenSource196 opens an existing mutable test clone with real FK/WAL semantics,
// without discovering or applying any host migration or initializing a Store.
func OpenSource196(ctx context.Context, path string) (*sql.DB, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("testfixture: private regular historical database required")
	}
	u := url.URL{Scheme: "file", Path: path}
	u.RawQuery = "mode=rw&_foreign_keys=on&_txlock=immediate&_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000"
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// ValidateSource196 checks physical rows/receipts and the source/host boundary.
func ValidateSource196(ctx context.Context, db *sql.DB, registry map[string]any) error {
	entries, err := source196Entries(registry)
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT version,description,success,checksum FROM _sqlx_migrations ORDER BY version`)
	if err != nil {
		return err
	}
	index := 0
	for rows.Next() {
		var version int64
		var description string
		var success bool
		var checksum []byte
		if err := rows.Scan(&version, &description, &success, &checksum); err != nil {
			rows.Close()
			return err
		}
		if index >= len(entries) {
			rows.Close()
			return errors.New("testfixture: host migration leaked into source196")
		}
		entry := entries[index]
		parts := strings.SplitN(strings.TrimSuffix(entry.File, ".sql"), "_", 2)
		if version != entry.Version || !success || len(parts) != 2 || description != strings.ReplaceAll(parts[1], "_", " ") || hex.EncodeToString(checksum) != entry.SHA384 {
			rows.Close()
			return errors.New("testfixture: historical migration receipt changed")
		}
		index++
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if index != 195 {
		return errors.New("testfixture: historical migration receipt missing")
	}
	var bindings, foreignKeys int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name='channel_conversation_bindings'`).Scan(&bindings); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		return err
	}
	if bindings != 0 || foreignKeys != 1 {
		return errors.New("testfixture: historical schema/FK boundary changed")
	}
	return nil
}
