package designhall

import (
	"context"
	"database/sql"
	"errors"
)

const ftsCreateSQL = `CREATE VIRTUAL TABLE IF NOT EXISTS design_search_fts USING fts5(artifact_id UNINDEXED,title,tags,body,story,project,tokenize='porter unicode61')`

func (s *Store) EnsureFTS(ctx context.Context) bool {
	if _, e := s.pool.Writer.ExecContext(ctx, ftsCreateSQL); e != nil {
		return false
	}
	_ = s.ensureFTSMap(ctx)
	return true
}
func (s *Store) ensureFTSMap(ctx context.Context) error {
	return s.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		exists, e := ftsMapExists(ctx, tx)
		if e != nil {
			return e
		}
		if !exists {
			for _, q := range []string{`CREATE TABLE design_search_fts_ids(artifact_id TEXT PRIMARY KEY,rid INTEGER NOT NULL)`, `INSERT OR REPLACE INTO design_search_fts_ids(artifact_id,rid) SELECT artifact_id,rowid FROM design_search_fts ORDER BY rowid`, `DELETE FROM design_search_fts WHERE rowid NOT IN(SELECT rid FROM design_search_fts_ids)`} {
				if _, e = tx.ExecContext(ctx, q); e != nil {
					return e
				}
			}
		}
		return nil
	})
}
func ftsMapExists(ctx context.Context, tx *sql.Tx) (bool, error) {
	var exists bool
	e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='design_search_fts_ids' AND type='table')`).Scan(&exists)
	return exists, e
}
func (s *Store) hasFTS(ctx context.Context) bool {
	var n int
	e := s.pool.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name='design_search_fts'`).Scan(&n)
	return e == nil && n > 0
}
func ftsInsert(ctx context.Context, tx *sql.Tx, id, title, tags, body, story, project string) (int64, error) {
	r, e := tx.ExecContext(ctx, `INSERT INTO design_search_fts(artifact_id,title,tags,body,story,project)VALUES(?,?,?,?,?,?)`, id, title, tags, body, story, project)
	if e != nil {
		return 0, e
	}
	return r.LastInsertId()
}
func ftsPoint(ctx context.Context, tx *sql.Tx, id string, rid int64) error {
	_, e := tx.ExecContext(ctx, `INSERT OR REPLACE INTO design_search_fts_ids(artifact_id,rid)VALUES(?,?)`, id, rid)
	return e
}

// Source index operations are best-effort: absent FTS is not a successful
// search, and no fabricated row is inserted into an alternative store.
func (s *Store) FTSIndex(ctx context.Context, id, title, tags, body, story, project string) {
	e := s.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		var rid int64
		e := tx.QueryRowContext(ctx, `SELECT rid FROM design_search_fts_ids WHERE artifact_id=?`, id).Scan(&rid)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		done := false
		if e == nil {
			r, e := tx.ExecContext(ctx, `UPDATE design_search_fts SET title=?,tags=?,body=?,story=?,project=? WHERE rowid=? AND artifact_id=?`, title, tags, body, story, project, rid, id)
			if e != nil {
				return e
			}
			n, e := r.RowsAffected()
			if e != nil {
				return e
			}
			done = n > 0
		}
		if !done {
			rid, e = ftsInsert(ctx, tx, id, title, tags, body, story, project)
			if e != nil {
				return e
			}
			return ftsPoint(ctx, tx, id, rid)
		}
		return nil
	})
	if e != nil && s.hasFTS(ctx) {
		_ = s.ftsPutScan(ctx, id, title, tags, body, story, project)
	}
}
func (s *Store) ftsPutScan(ctx context.Context, id, title, tags, body, story, project string) error {
	return s.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, `DELETE FROM design_search_fts WHERE artifact_id=?`, id); e != nil {
			return e
		}
		rid, e := ftsInsert(ctx, tx, id, title, tags, body, story, project)
		if e != nil {
			return e
		}
		mapped, e := ftsMapExists(ctx, tx)
		if e != nil {
			return e
		}
		if mapped {
			return ftsPoint(ctx, tx, id, rid)
		}
		return nil
	})
}
func (s *Store) ftsDelScan(ctx context.Context, id string) error {
	return s.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, `DELETE FROM design_search_fts WHERE artifact_id=?`, id); e != nil {
			return e
		}
		mapped, e := ftsMapExists(ctx, tx)
		if e != nil {
			return e
		}
		if mapped {
			_, e = tx.ExecContext(ctx, `DELETE FROM design_search_fts_ids WHERE artifact_id=?`, id)
			return e
		}
		return nil
	})
}
func (s *Store) FTSBody(ctx context.Context, id string) *string {
	var body string
	e := s.pool.Reader.QueryRowContext(ctx, `SELECT f.body FROM design_search_fts_ids m JOIN design_search_fts f ON f.rowid=m.rid WHERE m.artifact_id=? AND f.artifact_id=m.artifact_id`, id).Scan(&body)
	if e == nil {
		return &body
	}
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	e = s.pool.Reader.QueryRowContext(ctx, `SELECT body FROM design_search_fts WHERE artifact_id=? LIMIT 1`, id).Scan(&body)
	if e != nil {
		return nil
	}
	return &body
}
func (s *Store) FTSRemove(ctx context.Context, id string) {
	e := s.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		var rid int64
		e := tx.QueryRowContext(ctx, `SELECT rid FROM design_search_fts_ids WHERE artifact_id=?`, id).Scan(&rid)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM design_search_fts WHERE rowid=? AND artifact_id=?`, rid, id); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `DELETE FROM design_search_fts_ids WHERE artifact_id=?`, id)
		return e
	})
	if e != nil {
		_ = s.ftsDelScan(ctx, id)
	}
}
