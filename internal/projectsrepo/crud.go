package projectsrepo

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
)

func projectError(label string, e error) error {
	if e == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func (r *Repository) List(ctx context.Context, workspace string) ([]Project, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+columns+" FROM swarm_projects WHERE workspace_id = ? ORDER BY updated_at DESC, id", workspace)
	if e != nil {
		return nil, projectError("list projects", e)
	}
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		p, e := readProject(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, projectError("list projects", rows.Err())
}
func inputLists(p ProjectInput) (string, string) {
	refs, artifacts := p.References, p.Artifacts
	if refs == nil {
		refs = []string{}
	}
	if artifacts == nil {
		artifacts = []string{}
	}
	a, _ := json.Marshal(refs)
	b, _ := json.Marshal(artifacts)
	return string(a), string(b)
}
func (r *Repository) Create(ctx context.Context, workspace, user string, p ProjectInput) (Project, error) {
	if e := p.validate(); e != nil {
		return Project{}, e
	}
	id, now := core.NewID(), chronotime.Now().RFC3339()
	refs, artifacts := inputLists(p)
	status := p.Status
	if status == "" {
		status = "active"
	}
	_, e := r.store.Writer.ExecContext(ctx, `INSERT INTO swarm_projects (id, workspace_id, swarm_id, name, description, repo_path, goal_md, instructions_md, references_json, memory_md, decisions_md, artifacts_json, status, created_by, created_at, updated_at) VALUES (?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, workspace, strings.TrimSpace(p.Name), p.Description, p.RepoPath, p.GoalMD, p.InstructionsMD, refs, p.MemoryMD, p.DecisionsMD, artifacts, status, user, now, now)
	if e != nil {
		return Project{}, projectError("create project", e)
	}
	return r.Get(ctx, id)
}
func (r *Repository) Update(ctx context.Context, id string, p ProjectInput, version int64) (Project, error) {
	if e := p.validate(); e != nil {
		return Project{}, e
	}
	refs, artifacts := inputLists(p)
	status := p.Status
	if status == "" {
		status = "active"
	}
	result, e := r.store.Writer.ExecContext(ctx, `UPDATE swarm_projects SET name=?, description=?, repo_path=?, goal_md=?, instructions_md=?, references_json=?, memory_md=?, decisions_md=?, artifacts_json=?, status=?, context_version=context_version+1, updated_at=? WHERE id=? AND context_version=?`, strings.TrimSpace(p.Name), p.Description, p.RepoPath, p.GoalMD, p.InstructionsMD, refs, p.MemoryMD, p.DecisionsMD, artifacts, status, chronotime.Now().RFC3339(), id, version)
	if e != nil {
		return Project{}, projectError("update project", e)
	}
	n, e := result.RowsAffected()
	if e != nil {
		return Project{}, projectError("update project", e)
	}
	if n == 0 {
		return Project{}, core.Error{Kind: core.Conflict, Detail: "project changed; reload before saving"}
	}
	return r.Get(ctx, id)
}

// Keep row-decoding core errors (JSON lists/Chrono) rather than re-labeling them.
func preserveProjectError(label string, e error) error {
	var c core.Error
	if errors.As(e, &c) {
		return e
	}
	return projectError(label, e)
}
