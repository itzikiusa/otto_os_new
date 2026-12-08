package vault

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/core"
	"otto/internal/state"
	"strings"
	"time"
)

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}
type Store struct {
	pool   *state.Store
	reader queryer
	// Source test transaction counter boundary; nil during normal operation.
	indexCommitHook func()
}

func NewStore(pool *state.Store) *Store { return &Store{pool: pool, reader: pool.Reader} }
func (s *Store) Pool() *state.Store     { return s.pool }
func dbError(op string, e error) error {
	if e == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: op + ": " + e.Error()}
}
func now() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z") }
func (s *Store) CreateVault(ctx context.Context, ws, name, root string, okf bool) (int64, error) {
	var id int64
	e := s.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		var present int
		e := tx.QueryRowContext(ctx, "SELECT 1 FROM vaults WHERE root_path = ?", root).Scan(&present)
		if e == nil {
			return core.Error{Kind: core.Conflict, Detail: "vault already registered at " + root}
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return dbError("vault.create.dup", e)
		}
		res, e := tx.ExecContext(ctx, "INSERT INTO vaults (ws_id, name, root_path, okf, created_at) VALUES (?,?,?,?,?)", ws, name, root, okf, now())
		if e != nil {
			if strings.Contains(e.Error(), "UNIQUE") {
				return core.Error{Kind: core.Conflict, Detail: "vault already registered at " + root}
			}
			return dbError("vault.create", e)
		}
		id, e = res.LastInsertId()
		return dbError("vault.create", e)
	})
	return id, e
}

const vaultColumns = "v.id, v.ws_id, v.name, v.root_path, v.okf, v.created_at, v.last_scan_at, v.scan_state, (SELECT COUNT(*) FROM vault_notes n WHERE n.vault_id = v.id) AS notes, (SELECT COUNT(*) FROM vault_links l WHERE l.vault_id = v.id) AS links"

type rowScanner interface{ Scan(...any) error }

func scanVault(row rowScanner, counted bool) (VaultRec, error) {
	var v VaultRec
	var okf int64
	dest := []any{&v.ID, &v.WSID, &v.Name, &v.RootPath, &okf, &v.CreatedAt, &v.LastScanAt, &v.ScanState}
	if counted {
		dest = append(dest, &v.Notes, &v.Links)
	}
	e := row.Scan(dest...)
	v.OKF = okf != 0
	return v, e
}
func (s *Store) ListVaults(ctx context.Context) ([]VaultRec, error) {
	rows, e := s.reader.QueryContext(ctx, "SELECT "+vaultColumns+" FROM vaults v WHERE v.id IN (SELECT MIN(id) FROM vaults GROUP BY root_path) ORDER BY v.id")
	if e != nil {
		return nil, dbError("vault.list", e)
	}
	defer rows.Close()
	out := []VaultRec{}
	for rows.Next() {
		v, e := scanVault(rows, true)
		if e != nil {
			return nil, dbError("vault.list", e)
		}
		out = append(out, v)
	}
	return out, dbError("vault.list", rows.Err())
}
func (s *Store) GetVaultMetadata(ctx context.Context, id int64) (VaultRec, error) {
	v, e := scanVault(s.reader.QueryRowContext(ctx, "SELECT id, ws_id, name, root_path, okf, created_at, last_scan_at, scan_state FROM vaults WHERE id = ?", id), false)
	if errors.Is(e, sql.ErrNoRows) {
		return v, core.Error{Kind: core.NotFound, Detail: "vault"}
	}
	return v, dbError("vault.metadata", e)
}
func (s *Store) GetVault(ctx context.Context, id int64) (VaultRec, error) {
	v, e := scanVault(s.reader.QueryRowContext(ctx, "SELECT "+vaultColumns+" FROM vaults v WHERE v.id = ?", id), true)
	if errors.Is(e, sql.ErrNoRows) {
		return v, core.Error{Kind: core.NotFound, Detail: "vault"}
	}
	return v, dbError("vault.get", e)
}
func (s *Store) PatchVault(ctx context.Context, id int64, name *string, okf *bool) error {
	if name != nil {
		if _, e := s.pool.Writer.ExecContext(ctx, "UPDATE vaults SET name = ? WHERE id = ?", *name, id); e != nil {
			return dbError("vault.patch", e)
		}
	}
	if okf != nil {
		if _, e := s.pool.Writer.ExecContext(ctx, "UPDATE vaults SET okf = ? WHERE id = ?", *okf, id); e != nil {
			return dbError("vault.patch", e)
		}
	}
	return nil
}
func (s *Store) DeleteVault(ctx context.Context, id int64) error {
	for _, table := range []string{"vault_links", "vault_tags", "vault_files", "vault_notes", "vaults"} {
		col := "vault_id"
		if table == "vaults" {
			col = "id"
		}
		if _, e := s.pool.Writer.ExecContext(ctx, "DELETE FROM "+table+" WHERE "+col+" = ?", id); e != nil {
			return dbError("vault.delete", e)
		}
	}
	if _, e := s.pool.Writer.ExecContext(ctx, "DELETE FROM vault_fts WHERE rowid IN (SELECT rid FROM vault_fts_ids WHERE vault_id = ?)", id); e == nil {
		_, _ = s.pool.Writer.ExecContext(ctx, "DELETE FROM vault_fts_ids WHERE vault_id = ?", id)
	} else {
		_, _ = s.pool.Writer.ExecContext(ctx, "DELETE FROM vault_fts WHERE vault_id = ?", id)
	}
	return nil
}
func (s *Store) SetScanState(ctx context.Context, id int64, scan string, touch bool) error {
	var e error
	if touch {
		_, e = s.pool.Writer.ExecContext(ctx, "UPDATE vaults SET scan_state = ?, last_scan_at = ? WHERE id = ?", scan, now(), id)
	} else {
		_, e = s.pool.Writer.ExecContext(ctx, "UPDATE vaults SET scan_state = ? WHERE id = ?", scan, id)
	}
	return dbError("vault.scan_state", e)
}

type StatusCounts struct{ Notes, Links, Unresolved, Tags, Attachments int64 }

func (s *Store) statusCounts(ctx context.Context, id int64) (StatusCounts, error) {
	var c StatusCounts
	for _, q := range []struct {
		sql, op string
		dest    *int64
	}{{"SELECT COUNT(*) FROM vault_notes WHERE vault_id = ?", "vault.status.notes", &c.Notes}, {"SELECT COUNT(*) FROM vault_links WHERE vault_id = ?", "vault.status.links", &c.Links}, {"SELECT COUNT(*) FROM vault_links WHERE vault_id = ? AND dst_path IS NULL", "vault.status", &c.Unresolved}, {"SELECT COUNT(DISTINCT tag) FROM vault_tags WHERE vault_id = ?", "vault.status", &c.Tags}, {"SELECT COUNT(*) FROM vault_files WHERE vault_id = ?", "vault.status", &c.Attachments}} {
		if e := s.reader.QueryRowContext(ctx, q.sql, id).Scan(q.dest); e != nil {
			return c, dbError(q.op, e)
		}
	}
	return c, nil
}
func (s *Store) Status(ctx context.Context, id int64) (VaultStatus, error) {
	v, _, e := s.StatusWith(ctx, id, nil)
	return v, e
}
func (s *Store) StatusWith(ctx context.Context, id int64, cached *StatusCounts) (VaultStatus, StatusCounts, error) {
	v, e := s.GetVaultMetadata(ctx, id)
	if e != nil {
		return VaultStatus{}, StatusCounts{}, e
	}
	return s.StatusWithMetadata(ctx, v, cached)
}
func (s *Store) StatusWithMetadata(ctx context.Context, v VaultRec, cached *StatusCounts) (VaultStatus, StatusCounts, error) {
	var c StatusCounts
	var e error
	if cached == nil {
		c, e = s.statusCounts(ctx, v.ID)
	} else {
		c = *cached
	}
	if e != nil {
		return VaultStatus{}, c, e
	}
	return VaultStatus{ID: v.ID, ScanState: v.ScanState, LastScanAt: v.LastScanAt, Notes: c.Notes, Links: c.Links, Unresolved: c.Unresolved, Tags: c.Tags, Attachments: c.Attachments, TrackedRecovery: []string{}}, c, nil
}
