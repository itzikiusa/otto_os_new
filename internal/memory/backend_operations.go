package memory

import (
	"context"
	"database/sql"
	"errors"
	"github.com/mattn/go-sqlite3"
	"otto/internal/core"
	"otto/internal/orderedjson"
)

func (s *Service) Update(ctx context.Context, ws, id string, p MemoryPatch) (Memory, error) {
	if s.remote != nil {
		return s.remote.Update(ctx, ws, id, p)
	}
	fts := s.WarmFTS(ctx)
	var out Memory
	e := s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		cur, e := scanMemory(tx.QueryRowContext(ctx, "SELECT "+memoryColumns+" FROM memories WHERE id=? AND workspace_id=?", id, ws))
		if e != nil {
			return dbError("memory", e)
		}
		if p.Title != nil {
			cur.Title = *p.Title
		}
		if p.Body != nil {
			cur.Body = *p.Body
		}
		if p.Tags != nil {
			cur.Tags = *p.Tags
		}
		if p.Entities != nil {
			cur.Entities = *p.Entities
		}
		if p.Confidence != nil {
			cur.Confidence = *p.Confidence
		}
		if p.Salience != nil {
			cur.Salience = *p.Salience
		}
		if p.Active != nil {
			cur.Active = *p.Active
		}
		tags, _ := orderedjson.Marshal(cur.Tags)
		entities, _ := orderedjson.Marshal(cur.Entities)
		_, e = tx.ExecContext(ctx, "UPDATE memories SET title=?,body=?,tags_json=?,entities_json=?,confidence=?,salience=?,active=?,content_hash=?,version=version+1,updated_at=? WHERE id=? AND workspace_id=?", cur.Title, cur.Body, string(tags), string(entities), float64(cur.Confidence), float64(cur.Salience), cur.Active, ContentHash(cur.Body), s.now().RFC3339(), id, ws)
		if e != nil {
			var se sqlite3.Error
			if errors.As(e, &se) && (se.ExtendedCode == sqlite3.ErrConstraintUnique || se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey) {
				return core.Error{Kind: core.Conflict, Detail: DuplicateMemory}
			}
			return dbError("memory.update", e)
		}
		out, e = scanMemory(tx.QueryRowContext(ctx, "SELECT "+memoryColumns+" FROM memories WHERE id=? AND workspace_id=?", id, ws))
		if e != nil {
			return dbError("memory", e)
		}
		if fts {
			putFTSGuarded(ctx, tx, out)
		}
		return nil
	})
	return out, e
}

// Forget is the source simple deactivation endpoint, distinct from lifecycle
// SoftForget: no undo token, forgotten_at, state or FTS deletion is introduced.
func (s *Service) Forget(ctx context.Context, ws, id string) error {
	if s.remote != nil {
		return s.remote.Forget(ctx, ws, id)
	}
	return s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "UPDATE memories SET active=0,updated_at=? WHERE id=? AND workspace_id=?", s.now().RFC3339(), id, ws)
		if e != nil {
			return dbError("memory.forget", e)
		}
		return nil
	})
}
func (s *Service) Links(ctx context.Context, ws, id string) ([]MemoryLink, error) {
	if s.remote != nil {
		return s.remote.Links(ctx, ws, id)
	}
	return s.readLinks(ctx, "SELECT l.src_id,l.dst_id,l.rel,l.weight,l.certainty FROM memory_links l JOIN memories m ON m.id=l.src_id WHERE (l.src_id=? OR l.dst_id=?) AND m.workspace_id=?", id, id, ws)
}
func (s *Service) readLinks(ctx context.Context, query string, args ...any) ([]MemoryLink, error) {
	rows, e := s.store.Reader.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, dbError("memory.links", e)
	}
	defer rows.Close()
	out := []MemoryLink{}
	for rows.Next() {
		var l MemoryLink
		var weight float64
		if e = rows.Scan(&l.SrcID, &l.DstID, &l.Rel, &weight, &l.Certainty); e != nil {
			return nil, dbError("memory.links", e)
		}
		l.Weight = float32(weight)
		out = append(out, l)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("memory.links", e)
	}
	return out, nil
}
func (s *Service) localLinksVisible(ctx context.Context, ws string, id, viewer *string) ([]MemoryLink, error) {
	return s.readLinks(ctx, `SELECT l.src_id,l.dst_id,l.rel,l.weight,l.certainty FROM memory_links l JOIN memories s ON s.id=l.src_id JOIN memories d ON d.id=l.dst_id WHERE s.workspace_id=?1 AND d.workspace_id=?1 AND (?2 IS NULL OR l.src_id=?2 OR l.dst_id=?2) AND (?3 IS NULL OR ((s.visibility='shared' OR s.created_by=?3) AND (d.visibility='shared' OR d.created_by=?3)))`, ws, id, viewer)
}
func (s *Service) LinksVisible(ctx context.Context, ws, id string, viewer *string) ([]MemoryLink, error) {
	if _, e := s.GetVisible(ctx, ws, id, viewer); e != nil {
		return nil, e
	}
	if s.remote == nil {
		return s.localLinksVisible(ctx, ws, &id, viewer)
	}
	links, e := s.Links(ctx, ws, id)
	if e != nil {
		return nil, e
	}
	out := []MemoryLink{}
	for _, l := range links {
		other := l.SrcID
		if other == id {
			other = l.DstID
		}
		_, e = s.GetVisible(ctx, ws, other, viewer)
		if e == nil {
			out = append(out, l)
			continue
		}
		var p core.Error
		if errors.As(e, &p) && p.Kind == core.NotFound {
			continue
		}
		return nil, e
	}
	return out, nil
}
