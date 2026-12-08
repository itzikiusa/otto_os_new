package swarmrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
)

const projectStoryConflict = "a swarm project is already linked to this story"

func (r *Repository) ProjectForStory(ctx context.Context, story string) (*SwarmProject, error) {
	v, e := scanProject(r.store.Reader.QueryRowContext(ctx, "SELECT "+projectColumns+" FROM swarm_projects WHERE story_id=? ORDER BY created_at DESC LIMIT 1", story))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, convertedError("project for story", e)
	}
	return &v, nil
}
func (r *Repository) CreateProject(ctx context.Context, p NewProject) (SwarmProject, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	_, e := r.execUnique(ctx, "create project", projectStoryConflict, `INSERT INTO swarm_projects(id,swarm_id,workspace_id,name,description,repo_path,goal_md,story_id,status,order_idx,created_by,created_at,updated_at)VALUES(?,?,?,?,?,?,?,?,'active',?,?,?,?)`, id, p.SwarmID, p.WorkspaceID, p.Name, p.Description, p.RepoPath, p.GoalMD, p.StoryID, p.OrderIdx, p.CreatedBy, now, now)
	if e != nil {
		return SwarmProject{}, e
	}
	return r.GetProject(ctx, id)
}
func (r *Repository) UpdateProject(ctx context.Context, id string, p ProjectPatch) (SwarmProject, error) {
	cur, e := r.GetProject(ctx, id)
	if e != nil {
		return SwarmProject{}, e
	}
	skills, e := patchedJSONText(p.Skills, cur.Skills)
	if e != nil {
		return SwarmProject{}, e
	}
	now := chronotime.Now().RFC3339()
	_, e = r.execUnique(ctx, "update project", projectStoryConflict, `UPDATE swarm_projects SET name=?,description=?,repo_path=?,goal_md=?,story_id=?,skills_json=?,integration_branch=?,origin_channel=?,origin_chat=?,origin_thread=?,status=?,order_idx=?,updated_at=?,context_version=context_version+1,prompt_updated_by=COALESCE(?,prompt_updated_by),prompt_updated_at=CASE WHEN ? IS NULL THEN prompt_updated_at ELSE ? END WHERE id=?`, pick(p.Name, cur.Name), pick(p.Description, cur.Description), pick(p.RepoPath, cur.RepoPath), pick(p.GoalMD, cur.GoalMD), pick(p.StoryID, cur.StoryID), skills, pick(p.IntegrationBranch, cur.IntegrationBranch), pick(p.OriginChannel, cur.OriginChannel), pick(p.OriginChat, cur.OriginChat), pick(p.OriginThread, cur.OriginThread), pick(p.Status, cur.Status), pick(p.OrderIdx, cur.OrderIdx), now, p.PromptUpdatedBy, p.PromptUpdatedBy, now, id)
	if e != nil {
		return SwarmProject{}, e
	}
	return r.GetProject(ctx, id)
}
func (r *Repository) LinkStoryIfUnlinked(ctx context.Context, id, story string) (bool, error) {
	n, e := r.execUnique(ctx, "link project story", projectStoryConflict, "UPDATE swarm_projects SET story_id=?,updated_at=? WHERE id=? AND story_id IS NULL", story, chronotime.Now().RFC3339(), id)
	return n == 1, e
}
func (r *Repository) DeleteProject(ctx context.Context, id string) error {
	return r.transaction(ctx, "delete project begin", "delete project commit", func(tx *sql.Tx) error {
		if _, e := txExec(ctx, tx, "delete project goals", "DELETE FROM swarm_goals WHERE project_id=? OR task_id IN(SELECT id FROM swarm_tasks WHERE project_id=?)", id, id); e != nil {
			return e
		}
		for _, q := range []struct{ table, label string }{{"swarm_tasks", "delete project tasks"}, {"swarm_messages", "delete project messages"}} {
			if _, e := txExec(ctx, tx, q.label, "DELETE FROM "+q.table+" WHERE project_id=?", id); e != nil {
				return e
			}
		}
		_, e := txExec(ctx, tx, "delete project", "DELETE FROM swarm_projects WHERE id=?", id)
		return e
	})
}
