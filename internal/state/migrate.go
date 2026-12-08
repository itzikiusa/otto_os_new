package state

import (
	"bytes"
	"context"
	"crypto/sha512"
	"database/sql"
	"embed"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type migration struct {
	version     int64
	description string
	body        []byte
	checksum    [48]byte
}

func migrations() ([]migration, error) {
	rewrite, err := readMigrations(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	// The rewrite boot previously stopped before the release's scope schema.
	// Use the same embedded SQL and checksum for new and reopened rewrite profiles.
	scope, err := readMigration(releaseMigrationFiles, "release_migrations", "0232_mcp_server_scope.sql")
	if err != nil {
		return nil, err
	}
	rewrite = append(rewrite, scope)
	// Existing rewrite profiles are admitted as an ordered prefix of this
	// registry, including profiles that already have the signed 0232 row.
	sort.Slice(rewrite, func(i, j int) bool { return rewrite[i].version < rewrite[j].version })
	return rewrite, nil
}

func readMigrations(files embed.FS, directory string) ([]migration, error) {
	entries, e := files.ReadDir(directory)
	if e != nil {
		return nil, e
	}
	out := make([]migration, 0, len(entries))
	for _, f := range entries {
		m, err := readMigration(files, directory, f.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func readMigration(files embed.FS, directory, name string) (migration, error) {
	parts := strings.SplitN(strings.TrimSuffix(name, ".sql"), "_", 2)
	if len(parts) != 2 {
		return migration{}, fmt.Errorf("invalid migration %s", name)
	}
	version, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return migration{}, err
	}
	body, err := files.ReadFile(directory + "/" + name)
	if err != nil {
		return migration{}, err
	}
	return migration{version, strings.ReplaceAll(parts[1], "_", " "), body, sha512.Sum384(body)}, nil
}

const ledgerSQL = `CREATE TABLE IF NOT EXISTS _sqlx_migrations (
 version BIGINT PRIMARY KEY,
 description TEXT NOT NULL,
 installed_on TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
 success BOOLEAN NOT NULL,
 checksum BLOB NOT NULL,
 execution_time BIGINT NOT NULL
)`

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func tableExists(ctx context.Context, d queryer, name string) (bool, error) {
	var yes bool
	e := d.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)", name).Scan(&yes)
	return yes, e
}

func bootstrap(ctx context.Context, d *sql.DB, path string) error {
	ms, e := migrations()
	if e != nil {
		return e
	}
	return bootstrapWithMigrations(ctx, d, path, ms)
}

// bootstrapWithMigrations also exercises older immutable registries in rollback
// tests; normal Open always supplies the complete embedded migration set.
func bootstrapWithMigrations(ctx context.Context, d *sql.DB, path string, ms []migration) error {
	var e error
	snapshotBeforeMigrations(ctx, d, path, ms)
	if e = repairRenumbered(ctx, d); e != nil {
		return e
	}
	if _, e = d.ExecContext(ctx, ledgerSQL); e != nil {
		return fmt.Errorf("migrate ledger: %w", e)
	}
	applied := map[int64][]byte{}
	rows, e := d.QueryContext(ctx, "SELECT version,success,checksum FROM _sqlx_migrations")
	if e != nil {
		return e
	}
	for rows.Next() {
		var v int64
		var ok bool
		var hash []byte
		if e = rows.Scan(&v, &ok, &hash); e != nil {
			rows.Close()
			return e
		}
		if !ok {
			rows.Close()
			return fmt.Errorf("migration %d is dirty; repair required", v)
		}
		applied[v] = hash
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	known := map[int64]bool{}
	for _, m := range ms {
		known[m.version] = true
		if hash, ok := applied[m.version]; ok && !bytes.Equal(hash, m.checksum[:]) {
			return fmt.Errorf("migration %d was previously applied but has been modified", m.version)
		}
	}
	for v := range applied {
		if !known[v] {
			slog.Warn("database carries migration unknown to this build; leaving additive schema in place", "version", v)
		}
	}
	if e = preparePre13(ctx, d); e != nil {
		return fmt.Errorf("pre13 preservation; migrations not started: %w", e)
	}
	for _, m := range ms {
		if _, ok := applied[m.version]; ok {
			continue
		}
		if e = applyMigration(ctx, d, m); e != nil {
			return e
		}
	}
	if e = restorePre13(ctx, d); e != nil {
		return fmt.Errorf("pre13 restoration; rescue retained for retry: %w", e)
	}
	return nil
}
func applyMigration(ctx context.Context, d *sql.DB, m migration) error {
	tx, e := d.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	started := time.Now()
	if _, e = tx.ExecContext(ctx, string(m.body)); e != nil {
		return fmt.Errorf("migration %d (%s): %w", m.version, m.description, e)
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time) VALUES(?,?,1,?,?)", m.version, m.description, m.checksum[:], time.Since(started).Nanoseconds())
	if e != nil {
		return e
	}
	return tx.Commit()
}

type renumber struct {
	old         int
	description string
	new         int
}

var renumbered = []renumber{{103, "vault docs", 105}, {104, "vault docs runs", 106}, {115, "sessions transcript path", 121}, {116, "agent tasks source", 122}, {117, "transcript index", 123}, {116, "resource access", 119}, {117, "database changes", 120}, {115, "product epic tree", 124}}

func repairRenumbered(ctx context.Context, d *sql.DB) error {
	exists, e := tableExists(ctx, d, "_sqlx_migrations")
	if e != nil || !exists {
		return e
	}
	for _, r := range renumbered {
		res, e := d.ExecContext(ctx, "UPDATE _sqlx_migrations SET version=? WHERE version=? AND description=? AND NOT EXISTS(SELECT 1 FROM _sqlx_migrations WHERE version=?)", r.new, r.old, r.description, r.new)
		if e != nil {
			return fmt.Errorf("migration repair %d->%d: %w", r.old, r.new, e)
		}
		n, _ := res.RowsAffected()
		if n > 0 {
			slog.Warn("repaired renumbered migration", "description", r.description, "old", r.old, "new", r.new)
		}
	}
	return nil
}
