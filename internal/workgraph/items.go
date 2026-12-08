package workgraph

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
)

func (r *Repo) FindBySource(ctx context.Context, workspace string, kind WorkKind, source string) (*WorkItem, error) {
	v, e := scanItem(r.reader.QueryRowContext(ctx, "SELECT "+itemColumns+" FROM work_items WHERE workspace_id=? AND kind=? AND source_id=?", workspace, kind, source))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("find work item by source", e)
	}
	return &v, nil
}
func (r *Repo) FindSessionItem(ctx context.Context, workspace, source string) (*WorkItem, error) {
	v, e := scanItem(r.reader.QueryRowContext(ctx, "SELECT "+itemColumns+" FROM work_items WHERE workspace_id=? AND source_id=? AND kind IN ('session','external_trigger') LIMIT 1", workspace, source))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("find session work item", e)
	}
	return &v, nil
}
func (r *Repo) GetItem(ctx context.Context, workspace, id string) (WorkItem, error) {
	v, e := scanItem(r.reader.QueryRowContext(ctx, "SELECT "+itemColumns+" FROM work_items WHERE id=? AND workspace_id=?", id, workspace))
	return v, dbError("work item", e)
}
func (r *Repo) getUnscoped(ctx context.Context, id string) (WorkItem, error) {
	v, e := scanItem(r.reader.QueryRowContext(ctx, "SELECT "+itemColumns+" FROM work_items WHERE id=?", id))
	return v, dbError("get work item", e)
}
func same[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func sameOptional[T comparable](a, b *T) bool { return a == nil || same(a, b) }
func UpsertChanges(prev WorkItem, up WorkItemUpsert) bool {
	return !(prev.Title == up.Title && prev.Status == up.Status && same(prev.Owner, up.Owner) && prev.OwnerKind == up.OwnerKind && sameOptional(up.RepoID, prev.RepoID) && sameOptional(up.Branch, prev.Branch) && sameOptional(up.ResultSummary, prev.ResultSummary) && sameOptional(up.ContextSummary, prev.ContextSummary) && (up.CostSoFar == nil || *up.CostSoFar == prev.CostSoFar) && sameOptional(up.StartedByID, prev.StartedByID))
}
func (r *Repo) UpsertItem(ctx context.Context, up WorkItemUpsert) (UpsertResult, error) {
	now := chronotime.Now().RFC3339()
	prev, e := r.FindBySource(ctx, up.WorkspaceID, up.Kind, up.SourceID)
	if e != nil {
		return UpsertResult{}, e
	}
	if prev != nil {
		status := prev.Status
		if !UpsertChanges(*prev, up) {
			return UpsertResult{Item: *prev, PrevStatus: &status}, nil
		}
		_, e = r.write(ctx, "update work item", "UPDATE work_items SET title=?,status=?,owner=?,owner_kind=?,repo_id=COALESCE(?,repo_id),branch=COALESCE(?,branch),result_summary=COALESCE(?,result_summary),context_summary=COALESCE(?,context_summary),cost_so_far=COALESCE(?,cost_so_far),started_by_id=COALESCE(?,started_by_id),updated_at=? WHERE id=?", up.Title, up.Status, up.Owner, up.OwnerKind, up.RepoID, up.Branch, up.ResultSummary, up.ContextSummary, up.CostSoFar, up.StartedByID, now, prev.ID)
		if e != nil {
			return UpsertResult{}, e
		}
		item, e := r.getUnscoped(ctx, prev.ID)
		return UpsertResult{Item: item, PrevStatus: &status}, e
	}
	id := core.NewID()
	cost := 0.0
	if up.CostSoFar != nil {
		cost = *up.CostSoFar
	}
	_, e = r.write(ctx, "insert work item", "INSERT INTO work_items(id,workspace_id,kind,source_id,title,goal,status,owner,owner_kind,repo_id,branch,cost_so_far,risk_level,result_summary,context_summary,started_by_id,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", id, up.WorkspaceID, up.Kind, up.SourceID, up.Title, up.Goal, up.Status, up.Owner, up.OwnerKind, up.RepoID, up.Branch, cost, up.RiskLevel, up.ResultSummary, up.ContextSummary, up.StartedByID, now, now)
	if e != nil {
		return UpsertResult{}, e
	}
	item, e := r.getUnscoped(ctx, id)
	return UpsertResult{Item: item, Created: true}, e
}
func (r *Repo) ListItems(ctx context.Context, workspace string, f MissionFilter) ([]WorkItem, error) {
	limit := int64(200)
	if f.Limit != nil {
		limit = *f.Limit
	}
	limit = max(1, min(1000, limit))
	var like *string
	if f.Q != nil {
		v := "%" + LikeEscape(*f.Q) + "%"
		like = &v
	}
	return readList(ctx, r, "list work items", "SELECT "+itemColumns+" FROM work_items WHERE workspace_id=? AND (? IS NULL OR kind=?) AND (? IS NULL OR status=?) AND (? IS NULL OR risk_level=?) AND (? IS NULL OR title LIKE ? ESCAPE '\\') ORDER BY updated_at DESC LIMIT ?", scanItem, workspace, f.Kind, f.Kind, f.Status, f.Status, f.Risk, f.Risk, like, like, limit)
}
func (r *Repo) PatchItem(ctx context.Context, workspace, id string, risk *RiskLevel, goal, result *string) (WorkItem, error) {
	res, e := r.write(ctx, "patch work item", "UPDATE work_items SET risk_level=COALESCE(?,risk_level),goal=COALESCE(?,goal),result_summary=COALESCE(?,result_summary),updated_at=? WHERE id=? AND workspace_id=?", risk, goal, result, chronotime.Now().RFC3339(), id, workspace)
	if e != nil {
		return WorkItem{}, e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return WorkItem{}, dbError("patch work item", e)
	}
	if n == 0 {
		return WorkItem{}, core.Error{Kind: core.NotFound, Detail: "work item " + id}
	}
	return r.GetItem(ctx, workspace, id)
}
func (r *Repo) SetStatus(ctx context.Context, workspace, id string, status WorkStatus) error {
	_, e := r.write(ctx, "set work item status", "UPDATE work_items SET status=?,updated_at=? WHERE id=? AND workspace_id=?", status, chronotime.Now().RFC3339(), id, workspace)
	return e
}
func (r *Repo) SetCost(ctx context.Context, workspace, id string, cost float64) error {
	_, e := r.write(ctx, "set work item cost", "UPDATE work_items SET cost_so_far=?,updated_at=? WHERE id=? AND workspace_id=?", cost, chronotime.Now().RFC3339(), id, workspace)
	return e
}
func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }
