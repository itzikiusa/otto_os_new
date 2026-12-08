package memory

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
)

// FTS is runtime-derived state, as in the source: unavailable SQLite builds
// return false, transient errors stay retryable, and failed reconcile is logged.
func (s *Service) ensureFTS(ctx context.Context) (bool, error) {
	// Use the owned write admission before asking SQLite for its second writer
	// connection. Otherwise initial DDL can sit in sqlite3_busy_timeout while
	// Close waits for a canceled warmup, instead of canceling at admission.
	err := s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(mid UNINDEXED,ws UNINDEXED,title,body,tokenize='porter unicode61')`)
		return err
	})
	if err != nil {
		if strings.Contains(err.Error(), "no such module") {
			return false, nil
		}
		return false, dbError("memory.ensure_fts", err)
	}
	err = s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='memories_fts_ids' AND type='table')`).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `CREATE TABLE memories_fts_ids(mid TEXT PRIMARY KEY,rid INTEGER NOT NULL)`); err != nil {
			return err
		}
		var empty bool
		if err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM memories_fts)`).Scan(&empty); err != nil {
			return err
		}
		if empty {
			if _, err := tx.ExecContext(ctx, `INSERT INTO memories_fts(mid,ws,title,body) SELECT id,workspace_id,title,body FROM memories`); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO memories_fts_ids(mid,rid) SELECT mid,rowid FROM memories_fts ORDER BY rowid`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM memories_fts WHERE rowid NOT IN(SELECT rid FROM memories_fts_ids)`)
		return err
	})
	if err != nil {
		return false, dbError("memory.ensure_fts_map", err)
	}
	if _, err = s.ReconcileFTS(ctx); err != nil {
		slog.Warn("memory FTS reconcile failed", "error", err)
	}
	return true, nil
}
func (s *Service) ReconcileFTS(ctx context.Context) (uint64, error) {
	var fixed uint64
	err := s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		exec := func(query string, args ...any) error {
			r, err := tx.ExecContext(ctx, query, args...)
			if err != nil {
				return err
			}
			n, err := r.RowsAffected()
			fixed += uint64(n)
			return err
		}
		if err := exec(`DELETE FROM memories_fts_ids WHERE rid NOT IN(SELECT rowid FROM memories_fts)`); err != nil {
			return err
		}
		if err := exec(`DELETE FROM memories_fts WHERE rowid IN(SELECT rid FROM memories_fts_ids WHERE mid NOT IN(SELECT id FROM memories))`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memories_fts_ids WHERE mid NOT IN(SELECT id FROM memories)`); err != nil {
			return err
		}
		if err := exec(`DELETE FROM memories_fts WHERE rowid NOT IN(SELECT rid FROM memories_fts_ids)`); err != nil {
			return err
		}
		var max int64
		if err := tx.QueryRowContext(ctx, `SELECT IFNULL(MAX(rowid),0) FROM memories_fts`).Scan(&max); err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO memories_fts(mid,ws,title,body) SELECT id,workspace_id,title,body FROM memories WHERE id NOT IN(SELECT mid FROM memories_fts_ids)`)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		fixed += uint64(n)
		if n > 0 {
			if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO memories_fts_ids(mid,rid) SELECT mid,rowid FROM memories_fts WHERE rowid>?`, max); err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT i.rid,m.workspace_id,m.title,m.body FROM memories m JOIN memories_fts_ids i ON i.mid=m.id JOIN memories_fts f ON f.rowid=i.rid WHERE f.ws IS NOT m.workspace_id OR f.title IS NOT m.title OR f.body IS NOT m.body`)
		if err != nil {
			return err
		}
		type stale struct {
			rid             int64
			ws, title, body string
		}
		all := []stale{}
		for rows.Next() {
			var v stale
			if err = rows.Scan(&v.rid, &v.ws, &v.title, &v.body); err != nil {
				rows.Close()
				return err
			}
			all = append(all, v)
		}
		rowErr := rows.Err()
		rows.Close()
		if rowErr != nil {
			return rowErr
		}
		for _, v := range all {
			if _, err = tx.ExecContext(ctx, `UPDATE memories_fts SET ws=?,title=?,body=? WHERE rowid=?`, v.ws, v.title, v.body, v.rid); err != nil {
				return err
			}
		}
		fixed += uint64(len(all))
		return nil
	})
	if err != nil {
		return 0, dbError("memory.reconcile_fts", err)
	}
	return fixed, nil
}
