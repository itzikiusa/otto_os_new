package workgraph

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func (r *Repo) AddArtifact(ctx context.Context, a NewArtifact) (WorkArtifact, error) {
	var v WorkArtifact
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var e error
		v, e = scanArtifact(tx.QueryRowContext(ctx, "INSERT INTO work_artifacts(id,work_item_id,workspace_id,kind,title,\"ref\",payload_json,created_at) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING RETURNING "+artifactColumns, core.NewID(), a.WorkItemID, a.WorkspaceID, a.Kind, a.Title, a.Reference, payloadText(a.Payload), chronotime.Now().RFC3339()))
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		return e
	})
	if e != nil {
		return WorkArtifact{}, dbError("add work artifact", e)
	}
	if v.ID != "" {
		return v, nil
	}
	v, e = scanArtifact(r.reader.QueryRowContext(ctx, "SELECT "+artifactColumns+" FROM work_artifacts WHERE work_item_id=? AND kind=? AND \"ref\" IS ? LIMIT 1", a.WorkItemID, a.Kind, a.Reference))
	return v, dbError("get work artifact", e)
}
func (r *Repo) HasArtifact(ctx context.Context, id string, kind ArtifactKind, ref *string) (bool, error) {
	var one int
	e := r.reader.QueryRowContext(ctx, "SELECT 1 FROM work_artifacts WHERE work_item_id=? AND kind=? AND \"ref\" IS ? LIMIT 1", id, kind, ref).Scan(&one)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	return e == nil, dbError("check work artifact", e)
}
func (r *Repo) ArtifactKeys(ctx context.Context, id string) (map[ArtifactKey]struct{}, error) {
	rows, e := r.reader.QueryContext(ctx, "SELECT kind,\"ref\" FROM work_artifacts WHERE work_item_id=?", id)
	if e != nil {
		return nil, dbError("list work artifact keys", e)
	}
	defer rows.Close()
	keys := map[ArtifactKey]struct{}{}
	for rows.Next() {
		var kind string
		var ref *string
		if e = rows.Scan(&kind, &ref); e != nil {
			return nil, dbError("list work artifact keys", e)
		}
		key := ArtifactKey{Kind: kind}
		if ref != nil {
			key.Reference = *ref
			key.HasReference = true
		}
		keys[key] = struct{}{}
	}
	return keys, dbError("list work artifact keys", rows.Err())
}
func (r *Repo) ArtifactsFor(ctx context.Context, id string) ([]WorkArtifact, error) {
	return readList(ctx, r, "list work artifacts", "SELECT "+artifactColumns+" FROM work_artifacts WHERE work_item_id=? ORDER BY created_at DESC", scanArtifact, id)
}
