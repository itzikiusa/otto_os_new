package vault

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

func (s *Store) EnsureFTS(ctx context.Context) bool { ok, _ := s.tryEnsureFTS(ctx); return ok }
func (s *Store) tryEnsureFTS(ctx context.Context) (bool, error) {
	if _, e := s.pool.Writer.ExecContext(ctx, "CREATE VIRTUAL TABLE IF NOT EXISTS vault_fts USING fts5(vault_id UNINDEXED,path UNINDEXED,title,body,tokenize='unicode61 remove_diacritics 2')"); e != nil {
		if strings.Contains(e.Error(), "no such module: fts5") {
			return false, nil
		}
		return false, e
	}
	e := s.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		var exists bool
		if e := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='vault_fts_ids' AND type='table')").Scan(&exists); e != nil {
			return e
		}
		if !exists {
			for _, q := range []string{"CREATE TABLE vault_fts_ids(vault_id INTEGER NOT NULL,path TEXT NOT NULL,rid INTEGER NOT NULL,PRIMARY KEY(vault_id,path))", "INSERT OR REPLACE INTO vault_fts_ids(vault_id,path,rid) SELECT vault_id,path,rowid FROM vault_fts ORDER BY rowid", "DELETE FROM vault_fts WHERE rowid NOT IN (SELECT rid FROM vault_fts_ids)"} {
				if _, e := tx.ExecContext(ctx, q); e != nil {
					return e
				}
			}
		}
		_, e := tx.ExecContext(ctx, "UPDATE vault_notes SET mtime_ns=-1 WHERE NOT EXISTS (SELECT 1 FROM vault_fts_ids i JOIN vault_fts f ON f.rowid=i.rid WHERE i.vault_id=vault_notes.vault_id AND i.path=vault_notes.path)")
		return e
	})
	return e == nil, e
}
func ftsPutConn(ctx context.Context, tx *sql.Tx, id int64, path, title, body string) error {
	var rid int64
	e := tx.QueryRowContext(ctx, "SELECT rid FROM vault_fts_ids WHERE vault_id=? AND path=?", id, path).Scan(&rid)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if e == nil {
		res, e := tx.ExecContext(ctx, "UPDATE vault_fts SET title=?,body=? WHERE rowid=?", title, body, rid)
		if e != nil {
			return e
		}
		if affected, _ := res.RowsAffected(); affected > 0 {
			return nil
		}
	}
	res, e := tx.ExecContext(ctx, "INSERT INTO vault_fts(vault_id,path,title,body) VALUES(?,?,?,?)", id, path, title, body)
	if e != nil {
		return e
	}
	rid, e = res.LastInsertId()
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, "INSERT OR REPLACE INTO vault_fts_ids(vault_id,path,rid) VALUES(?,?,?)", id, path, rid)
	return e
}
func ftsDelConn(ctx context.Context, tx *sql.Tx, id int64, path string) error {
	var rid int64
	e := tx.QueryRowContext(ctx, "SELECT rid FROM vault_fts_ids WHERE vault_id=? AND path=?", id, path).Scan(&rid)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "DELETE FROM vault_fts WHERE rowid=?", rid); e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, "DELETE FROM vault_fts_ids WHERE vault_id=? AND path=?", id, path)
	return e
}
func (s *Store) FTSIndex(ctx context.Context, id int64, path, title, body string) {
	_ = s.pool.WithWrite(ctx, func(tx *sql.Tx) error { return ftsPutConn(ctx, tx, id, path, title, body) })
}
func (s *Store) FTSRemove(ctx context.Context, id int64, path string) {
	_ = s.pool.WithWrite(ctx, func(tx *sql.Tx) error { return ftsDelConn(ctx, tx, id, path) })
}
