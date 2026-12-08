package proof

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
)

type PackCursor struct{ UpdatedAt, ID string }
type PackFilter struct {
	Status, Kind, WorkItemID *string
	Limit                    *uint32
	After                    *PackCursor
	IncludeArchived          bool
}

func (r *Repository) ListPacksPage(ctx context.Context, workspace string, filter PackFilter) ([]Pack, *PackCursor, error) {
	query := "SELECT " + packColumns + " FROM proof_packs WHERE workspace_id=?"
	args := []any{workspace}
	if !filter.IncludeArchived {
		query += " AND archived_at IS NULL"
	}
	if filter.Status != nil {
		query += " AND status=?"
		args = append(args, *filter.Status)
	}
	if filter.Kind != nil {
		query += " AND work_item_kind=?"
		args = append(args, *filter.Kind)
	}
	if filter.WorkItemID != nil {
		query += " AND work_item_id=?"
		args = append(args, *filter.WorkItemID)
	}
	if filter.After != nil {
		query += " AND (updated_at < ? OR (updated_at = ? AND id < ?))"
		args = append(args, filter.After.UpdatedAt, filter.After.UpdatedAt, filter.After.ID)
	}
	query += " ORDER BY updated_at DESC,id DESC"
	if filter.Limit != nil {
		query += " LIMIT ?"
		args = append(args, max(*filter.Limit, 1))
	}
	rows, err := r.store.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, storageError("list proof packs", err)
	}
	defer rows.Close()
	packs := []Pack{}
	for rows.Next() {
		p, err := scanPack(rows)
		if err != nil {
			return nil, nil, err
		}
		packs = append(packs, p)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	var next *PackCursor
	if filter.Limit != nil && len(packs) >= int(max(*filter.Limit, 1)) {
		last := packs[len(packs)-1]
		next = &PackCursor{last.UpdatedAt, last.ID}
	}
	return packs, next, nil
}
func (r *Repository) ListPacks(ctx context.Context, workspace string, status, kind, item *string) ([]Pack, error) {
	p, _, e := r.ListPacksPage(ctx, workspace, PackFilter{Status: status, Kind: kind, WorkItemID: item})
	return p, e
}
func (r *Repository) ArchiveStaleSessionPacks(ctx context.Context, workspace, cutoff string, apply bool) (uint64, error) {
	match := "workspace_id=? AND work_item_kind='session' AND archived_at IS NULL AND status!='waived' AND updated_at<? AND NOT EXISTS(SELECT 1 FROM proof_artifacts a WHERE a.proof_pack_id=proof_packs.id)"
	if !apply {
		var count int64
		err := r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM proof_packs WHERE "+match, workspace, cutoff).Scan(&count)
		if err != nil {
			return 0, storageError("count stale session packs", err)
		}
		return uint64(max(count, 0)), nil
	}
	var count int64
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, e := tx.ExecContext(ctx, "UPDATE proof_packs SET archived_at=? WHERE "+match, chronotime.Now().RFC3339(), workspace, cutoff)
		if e != nil {
			return e
		}
		count, e = result.RowsAffected()
		return e
	})
	if err != nil {
		return 0, storageError("archive stale session packs", err)
	}
	return uint64(count), nil
}
func (r *Repository) write(ctx context.Context, label, query string, args ...any) error {
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, query, args...); return err })
	if err != nil {
		return storageError(label, err)
	}
	return nil
}
func (r *Repository) CreatePack(ctx context.Context, workspace string, kind WorkItemKind, item, title, by string, parent *string) (Pack, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	err := r.write(ctx, "create proof pack", "INSERT INTO proof_packs(id,workspace_id,work_item_kind,work_item_id,title,status,summary,risk_score,parent_pack_id,created_by,created_at,updated_at) VALUES(?,?,?,?,?,'missing','',0,?,?,?,?)", id, workspace, kind, item, title, parent, by, now, now)
	if err != nil {
		return Pack{}, err
	}
	return r.GetPack(ctx, id)
}
func (r *Repository) UpdateMeta(ctx context.Context, id string, title, summary *string) error {
	return r.write(ctx, "update proof pack meta", "UPDATE proof_packs SET title=COALESCE(?,title),summary=COALESCE(?,summary),updated_at=? WHERE id=?", title, summary, chronotime.Now().RFC3339(), id)
}
func (r *Repository) SetRepoLink(ctx context.Context, id string, repo *string, pr *int64) error {
	return r.write(ctx, "set proof pack repo link", "UPDATE proof_packs SET repo_id=COALESCE(?,repo_id),pr_number=COALESCE(?,pr_number),updated_at=? WHERE id=?", repo, pr, chronotime.Now().RFC3339(), id)
}
func (r *Repository) Waive(ctx context.Context, id, by, reason string) error {
	now := chronotime.Now().RFC3339()
	return r.write(ctx, "waive proof pack", "UPDATE proof_packs SET status='waived',waived_by=?,waived_reason=?,waived_at=?,updated_at=? WHERE id=?", by, reason, now, now, id)
}
func (r *Repository) SetParent(ctx context.Context, id, parent string) error {
	return r.write(ctx, "set proof pack parent", "UPDATE proof_packs SET parent_pack_id=?,updated_at=? WHERE id=? AND (parent_pack_id IS NULL OR parent_pack_id<>?)", parent, chronotime.Now().RFC3339(), id, parent)
}
func (r *Repository) DeletePack(ctx context.Context, id string) error {
	return r.write(ctx, "delete proof pack", "DELETE FROM proof_packs WHERE id=?", id)
}
func (r *Repository) DeleteArtifact(ctx context.Context, id string) error {
	return r.write(ctx, "delete proof artifact", "DELETE FROM proof_artifacts WHERE id=?", id)
}
func (r *Repository) SetArtifactRef(ctx context.Context, id, content string) error {
	return r.write(ctx, "set artifact content_ref", "UPDATE proof_artifacts SET content_ref=?,updated_at=? WHERE id=?", content, chronotime.Now().RFC3339(), id)
}
func (r *Repository) ListChildren(ctx context.Context, parent string) ([]Pack, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+packColumns+" FROM proof_packs WHERE parent_pack_id=? ORDER BY updated_at DESC", parent)
	if e != nil {
		return nil, storageError("list child proof packs", e)
	}
	defer rows.Close()
	out := []Pack{}
	for rows.Next() {
		p, e := scanPack(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *Repository) SetStatusRisk(ctx context.Context, id string, status ProofStatus, risk uint8) error {
	return r.write(ctx, "set proof pack status/risk", "UPDATE proof_packs SET status=?,risk_score=?,updated_at=? WHERE id=?", status, risk, chronotime.Now().RFC3339(), id)
}
