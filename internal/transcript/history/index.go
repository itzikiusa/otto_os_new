// Package history owns transcript-specific index SQL and bounded filesystem
// indexing. It reads only the explicit roots supplied by its host.
package history

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
	"strings"
)

type IndexRow struct {
	Path, Provider                                                      string
	ProviderSessionID, CWD, Title, FirstPrompt, StartedAt, LastActiveAt *string
	Mtime, Size                                                         int64
	Turns                                                               *int64
	IndexedAt                                                           string
}
type Stamp struct{ Mtime, Size int64 }
type IndexRepo struct{ store *state.Store }

func NewIndexRepo(store *state.Store) *IndexRepo { return &IndexRepo{store} }
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}

const columns = "path,provider,provider_session_id,cwd,title,first_prompt,started_at,last_active_at,mtime,size,turns,indexed_at"

type scanner interface{ Scan(...any) error }

func scanIndex(s scanner) (IndexRow, error) {
	var r IndexRow
	e := s.Scan(&r.Path, &r.Provider, &r.ProviderSessionID, &r.CWD, &r.Title, &r.FirstPrompt, &r.StartedAt, &r.LastActiveAt, &r.Mtime, &r.Size, &r.Turns, &r.IndexedAt)
	return r, e
}
func (r *IndexRepo) Upsert(ctx context.Context, row IndexRow) error {
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO transcript_index(path,provider,provider_session_id,cwd,title,first_prompt,started_at,last_active_at,mtime,size,turns,indexed_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(path) DO UPDATE SET provider=excluded.provider,provider_session_id=excluded.provider_session_id,cwd=excluded.cwd,title=COALESCE(excluded.title,transcript_index.title),first_prompt=COALESCE(excluded.first_prompt,transcript_index.first_prompt),started_at=COALESCE(excluded.started_at,transcript_index.started_at),last_active_at=COALESCE(excluded.last_active_at,transcript_index.last_active_at),mtime=excluded.mtime,size=excluded.size,turns=excluded.turns,indexed_at=excluded.indexed_at`, row.Path, row.Provider, row.ProviderSessionID, row.CWD, row.Title, row.FirstPrompt, row.StartedAt, row.LastActiveAt, row.Mtime, row.Size, row.Turns, chronotime.Now().RFC3339())
		return e
	})
	return dbError("upsert transcript index", e)
}
func (r *IndexRepo) Get(ctx context.Context, path string) (*IndexRow, error) {
	row, e := scanIndex(r.store.Reader.QueryRowContext(ctx, "SELECT "+columns+" FROM transcript_index WHERE path=?", path))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("transcript index", e)
	}
	return &row, nil
}
func (r *IndexRepo) query(ctx context.Context, label, q string, args ...any) ([]IndexRow, error) {
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []IndexRow{}
	for rows.Next() {
		row, e := scanIndex(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, row)
	}
	return out, dbError(label, rows.Err())
}
func (r *IndexRepo) List(ctx context.Context) ([]IndexRow, error) {
	return r.query(ctx, "transcript index", "SELECT "+columns+" FROM transcript_index ORDER BY last_active_at DESC,path")
}
func (r *IndexRepo) ListPage(ctx context.Context, before *string, limit int64) ([]IndexRow, error) {
	return r.query(ctx, "transcript index", "SELECT "+columns+" FROM transcript_index WHERE (? IS NULL OR last_active_at < ?) ORDER BY last_active_at DESC,path LIMIT ?", before, before, limit)
}
func (r *IndexRepo) Stamps(ctx context.Context) (map[string]Stamp, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT path,mtime,size FROM transcript_index")
	if e != nil {
		return nil, dbError("transcript index", e)
	}
	defer rows.Close()
	out := map[string]Stamp{}
	for rows.Next() {
		var path string
		var stamp Stamp
		if e := rows.Scan(&path, &stamp.Mtime, &stamp.Size); e != nil {
			return nil, dbError("transcript index", e)
		}
		out[path] = stamp
	}
	return out, dbError("transcript index", rows.Err())
}
func (r *IndexRepo) Retain(ctx context.Context, paths map[string]bool) (uint64, error) {
	stamps, e := r.Stamps(ctx)
	if e != nil {
		return 0, e
	}
	var n uint64
	for p := range stamps {
		if paths[p] {
			continue
		}
		e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
			_, e := tx.ExecContext(ctx, "DELETE FROM transcript_index WHERE path=?", p)
			return e
		})
		if e != nil {
			return n, dbError("delete transcript index", e)
		}
		n++
	}
	return n, nil
}
func (r *IndexRepo) ByProviderSessionIDs(ctx context.Context, ids []string) ([]IndexRow, error) {
	return r.chunked(ctx, "transcript index", "provider_session_id", ids)
}
func (r *IndexRepo) IndexedPaths(ctx context.Context, paths []string) ([]IndexRow, error) {
	return r.chunked(ctx, "history path metadata", "path", paths)
}
func (r *IndexRepo) chunked(ctx context.Context, label, field string, values []string) ([]IndexRow, error) {
	out := []IndexRow{}
	for start := 0; start < len(values); start += 200 {
		end := min(start+200, len(values))
		args := make([]any, end-start)
		for i, v := range values[start:end] {
			args[i] = v
		}
		q := "SELECT " + columns + " FROM transcript_index WHERE " + field + " IN (" + strings.TrimRight(strings.Repeat("?,", len(args)), ",") + ")"
		rows, e := r.query(ctx, label, q, args...)
		if e != nil {
			return nil, e
		}
		out = append(out, rows...)
	}
	return out, nil
}
