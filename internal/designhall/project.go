package designhall

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"otto/internal/core"
)

const projectSelect = `SELECT p.id,p.workspace_id,p.name,p.description,p.epic_story_id,p.swarm_project_id,p.brand_kit_id,p.cover_artifact_id,p.archived,p.meta_json,p.created_by,p.created_at,p.updated_at,(SELECT COUNT(*) FROM design_artifacts a WHERE a.project_id=p.id AND a.status!='archived') FROM design_projects p`

func scanProject(row rowScanner) (*DesignProject, error) {
	var p DesignProject
	var archived int64
	var count nullableI64Projection
	var meta, created, updated string
	e := row.Scan(&p.ID, &p.WorkspaceID, &p.Name, &p.Description, &p.EpicStoryID, &p.SwarmProjectID, &p.BrandKitID, &p.CoverArtifactID, &archived, &meta, &p.CreatedBy, &created, &updated, &count)
	if e != nil {
		return nil, e
	}
	if count.value != nil {
		p.ArtifactCount = *count.value
	}
	p.Archived = archived != 0
	p.Meta = jsonOr(meta, []byte(`{}`))
	p.CreatedAt, e = timestamp(created)
	if e != nil {
		return nil, e
	}
	p.UpdatedAt, e = timestamp(updated)
	if e != nil {
		return nil, e
	}
	return &p, nil
}
func (s *Store) GetProject(ctx context.Context, id string) (*DesignProject, error) {
	p, e := scanProject(s.pool.Reader.QueryRowContext(ctx, projectSelect+` WHERE p.id=?`, id))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, wrapDB("design.project.get", e)
	}
	return p, nil
}
func wrapDB(label string, e error) error {
	var ce core.Error
	if errors.As(e, &ce) {
		return e
	}
	return databaseError(label, e)
}
func (s *Store) requireProject(ctx context.Context, id string) (DesignProject, error) {
	p, e := s.GetProject(ctx, id)
	if e != nil {
		return DesignProject{}, e
	}
	if p == nil {
		return DesignProject{}, core.Error{Kind: core.NotFound, Detail: "design project " + id}
	}
	return *p, nil
}
func (s *Store) CreateProject(ctx context.Context, p NewProject) (DesignProject, error) {
	id := core.NewID()
	stamp := nowStamp()
	meta, e := valueString(p.Meta)
	if e != nil {
		return DesignProject{}, e
	}
	_, e = s.pool.Writer.ExecContext(ctx, `INSERT INTO design_projects(id,workspace_id,name,description,epic_story_id,swarm_project_id,brand_kit_id,cover_artifact_id,archived,meta_json,created_by,created_at,updated_at)VALUES(?,?,?,?,?,?,?,NULL,0,?,?,?,?)`, id, p.WorkspaceID, p.Name, p.Description, p.EpicStoryID, p.SwarmProjectID, p.BrandKitID, meta, p.CreatedBy, stamp, stamp)
	if e != nil {
		return DesignProject{}, databaseError("design.project.create", e)
	}
	return s.requireProject(ctx, id)
}
func placeholders(n int) string {
	if n == 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
func (s *Store) ListProjects(ctx context.Context, workspaces *[]string, includeArchived bool) ([]DesignProject, error) {
	out := []DesignProject{}
	q := projectSelect + ` WHERE 1=1`
	args := []any{}
	if workspaces != nil {
		if len(*workspaces) == 0 {
			return out, nil
		}
		q += ` AND p.workspace_id IN (` + placeholders(len(*workspaces)) + `)`
		for _, w := range *workspaces {
			args = append(args, w)
		}
	}
	if !includeArchived {
		q += ` AND p.archived=0`
	}
	q += ` ORDER BY p.updated_at DESC`
	rows, e := s.pool.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, databaseError("design.project.list", e)
	}
	defer rows.Close()
	for rows.Next() {
		p, e := scanProject(rows)
		if e != nil {
			return nil, wrapDB("design.project.list", e)
		}
		out = append(out, *p)
	}
	if e = rows.Err(); e != nil {
		return nil, databaseError("design.project.list", e)
	}
	return out, nil
}
func (s *Store) WriteProject(ctx context.Context, p DesignProject) (DesignProject, error) {
	meta, e := valueString(p.Meta)
	if e != nil {
		return DesignProject{}, e
	}
	r, e := s.pool.Writer.ExecContext(ctx, `UPDATE design_projects SET name=?,description=?,epic_story_id=?,swarm_project_id=?,brand_kit_id=?,cover_artifact_id=?,archived=?,meta_json=?,updated_at=? WHERE id=?`, p.Name, p.Description, p.EpicStoryID, p.SwarmProjectID, p.BrandKitID, p.CoverArtifactID, p.Archived, meta, nowStamp(), p.ID)
	if e != nil {
		return DesignProject{}, databaseError("design.project.update", e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return DesignProject{}, databaseError("design.project.update", e)
	}
	if n == 0 {
		return DesignProject{}, core.Error{Kind: core.NotFound, Detail: "design project " + p.ID}
	}
	return s.requireProject(ctx, p.ID)
}
func (s *Store) DeleteProject(ctx context.Context, id string) error {
	r, e := s.pool.Writer.ExecContext(ctx, `DELETE FROM design_projects WHERE id=? AND NOT EXISTS(SELECT 1 FROM design_artifacts WHERE project_id=?)`, id, id)
	if e != nil {
		return databaseError("design.project.delete", e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return databaseError("design.project.delete", e)
	}
	if n == 1 {
		return nil
	}
	var count int64
	e = s.pool.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM design_artifacts WHERE project_id=?`, id).Scan(&count)
	if e != nil {
		return databaseError("design.project.delete.count", e)
	}
	if count > 0 {
		p, e := s.GetProject(ctx, id)
		if e != nil {
			return e
		}
		if p != nil {
			return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("design project %s still files %d artifact(s); move or archive them first", id, count)}
		}
	}
	return core.Error{Kind: core.NotFound, Detail: "design project " + id}
}
func (s *Store) KnownWorkspaces(ctx context.Context) ([]string, error) {
	return s.stringRows(ctx, "design.workspaces", `SELECT workspace_id FROM design_projects UNION SELECT workspace_id FROM design_artifacts`)
}
func (s *Store) stringRows(ctx context.Context, label, q string, args ...any) ([]string, error) {
	rows, e := s.pool.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, databaseError(label, e)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if e = rows.Scan(&v); e != nil {
			return nil, databaseError(label, e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, databaseError(label, e)
	}
	return out, nil
}
