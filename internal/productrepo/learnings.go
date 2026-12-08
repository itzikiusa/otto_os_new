package productrepo

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
)

const learningColumns = `id,workspace_id,kind,title,body,tags,refs_json,source_story_id,active,created_by,created_at,updated_at`

func scanLearning(row rowScanner, label string) (v ProductLearning, e error) {
	var active int64
	var a, b string
	e = row.Scan(&v.ID, &v.WorkspaceID, &v.Kind, &v.Title, &v.Body, &v.Tags, &v.RefsJSON, &v.SourceStoryID, &active, &v.CreatedBy, &a, &b)
	if e != nil {
		return v, dbError(label, e)
	}
	v.Active = active != 0
	v.CreatedAt, e = timestamp(a)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(b)
	return
}
func (r *Repository) CreateLearning(ctx context.Context, v NewLearning) (ProductLearning, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "create learning", `INSERT INTO product_learnings(id,workspace_id,kind,title,body,tags,refs_json,source_story_id,active,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,1,?,?,?)`, id, v.WorkspaceID, v.Kind, v.Title, v.Body, v.Tags, v.RefsJSON, v.SourceStoryID, v.CreatedBy, now, now)
	if e != nil {
		return ProductLearning{}, e
	}
	return r.GetLearning(ctx, id)
}
func (r *Repository) GetLearning(ctx context.Context, id string) (ProductLearning, error) {
	return scanLearning(r.store.Reader.QueryRowContext(ctx, `SELECT `+learningColumns+` FROM product_learnings WHERE id=?`, id), "get learning")
}
func (r *Repository) ListLearnings(ctx context.Context, active bool) ([]ProductLearning, error) {
	where := ""
	label := "list learnings"
	if active {
		where = "WHERE active=1 "
		label = "list learnings active"
	}
	return queryList(ctx, r, label, `SELECT `+learningColumns+` FROM product_learnings `+where+`ORDER BY created_at DESC`, scanLearning)
}
func (r *Repository) UpdateLearning(ctx context.Context, id string, p LearningPatch) (ProductLearning, error) {
	v, e := r.GetLearning(ctx, id)
	if e != nil {
		return v, e
	}
	assign(&v.Kind, p.Kind)
	assign(&v.Title, p.Title)
	assign(&v.Body, p.Body)
	assign(&v.Tags, p.Tags)
	assign(&v.RefsJSON, p.RefsJSON)
	assign(&v.Active, p.Active)
	e = r.write(ctx, "update learning", `UPDATE product_learnings SET kind=?,title=?,body=?,tags=?,refs_json=?,active=?,updated_at=? WHERE id=?`, v.Kind, v.Title, v.Body, v.Tags, v.RefsJSON, v.Active, chronotime.Now().RFC3339(), id)
	if e != nil {
		return v, e
	}
	return r.GetLearning(ctx, id)
}
func (r *Repository) DeleteLearning(ctx context.Context, id string) error {
	return r.write(ctx, "delete learning", `DELETE FROM product_learnings WHERE id=?`, id)
}
