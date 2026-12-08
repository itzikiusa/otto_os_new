package memory

import (
	"context"
	"database/sql"
	"errors"
)

type ListFilter struct {
	Collection, Kind, StoryID, Tag *string
	IncludeInactive                bool
	Limit                          int64
	// Viewer is trusted host context; nil is internal/system visibility.
	Viewer *string
}

func (s *Service) List(ctx context.Context, ws string, f ListFilter) ([]Memory, error) {
	if s.remote != nil {
		return s.remote.List(ctx, ws, f)
	}
	query := "SELECT " + memoryColumns + " FROM memories WHERE workspace_id=?"
	args := []any{ws}
	if !f.IncludeInactive {
		query += " AND active=1"
	}
	for _, field := range []struct {
		column string
		value  *string
	}{{"collection", f.Collection}, {"kind", f.Kind}, {"story_id", f.StoryID}} {
		if field.value != nil {
			query += " AND " + field.column + "=?"
			args = append(args, *field.value)
		}
	}
	if f.Tag != nil {
		query += " AND tags_json LIKE ?"
		args = append(args, "%\""+*f.Tag+"\"%")
	}
	if f.Viewer != nil {
		query += " AND (visibility='shared' OR created_by=?)"
		args = append(args, *f.Viewer)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	query += " ORDER BY updated_at DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.store.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, dbError("memory.list", err)
	}
	defer rows.Close()
	out := []Memory{}
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, dbError("memory.list", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("memory.list", err)
	}
	return out, nil
}

// FindByHash matches only active rows, unlike Save's reactivation-aware lookup.
// It is an internal repository operation, without a caller visibility filter.
func (s *Service) FindByHash(ctx context.Context, ws, collection string, scope Scope, story *string, hash string) (*Memory, error) {
	m, err := scanMemory(s.store.Reader.QueryRowContext(ctx, "SELECT "+memoryColumns+" FROM memories WHERE workspace_id=? AND collection=? AND scope=? AND IFNULL(story_id,'')=IFNULL(?,'') AND content_hash=? AND active=1", ws, collection, scope, story, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError("memory.find_by_hash", err)
	}
	return &m, nil
}
