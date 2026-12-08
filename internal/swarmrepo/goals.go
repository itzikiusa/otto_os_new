package swarmrepo

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func stampPromptEditor(ctx context.Context, tx *sql.Tx, scope PromptScope, id, user, now string) error {
	table := "swarm_tasks"
	switch scope {
	case PromptProject:
		table = "swarm_projects"
	case PromptSwarm:
		table = "swarms"
	}
	_, e := txExec(ctx, tx, "stamp prompt editor", "UPDATE "+table+" SET prompt_updated_by=?,prompt_updated_at=? WHERE id=?", user, now, id)
	return e
}
func stampGoalEditor(ctx context.Context, tx *sql.Tx, id string, task, project, swarm *string, user string) error {
	if _, e := txExec(ctx, tx, "set goal editor", "UPDATE swarm_goals SET updated_by=? WHERE id=?", user, id); e != nil {
		return e
	}
	scope, owner := PromptTask, task
	if owner == nil {
		scope, owner = PromptProject, project
	}
	if owner == nil {
		scope, owner = PromptSwarm, swarm
	}
	if owner != nil {
		return stampPromptEditor(ctx, tx, scope, *owner, user, chronotime.Now().RFC3339())
	}
	return nil
}
func insertGoal(ctx context.Context, tx *sql.Tx, label, id string, g NewGoal, now string) error {
	_, e := txExec(ctx, tx, label, `INSERT INTO swarm_goals(id,swarm_id,workspace_id,project_id,task_id,kind,title,description,metric,comparator,target_value,block_value,verify_cmd,max_retries,blocking,status,iterations,order_idx,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending',0,?,?,?,?)`, id, g.SwarmID, g.WorkspaceID, g.ProjectID, g.TaskID, g.Kind, g.Title, g.Description, g.Metric, g.Comparator, g.TargetValue, g.BlockValue, g.VerifyCmd, g.MaxRetries, g.Blocking, g.OrderIdx, g.CreatedBy, now, now)
	return e
}
func (r *Repository) CreateGoal(ctx context.Context, g NewGoal) (SwarmGoal, error) {
	return r.CreateGoalBy(ctx, g, nil)
}
func (r *Repository) CreateGoalBy(ctx context.Context, g NewGoal, editor *string) (SwarmGoal, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	e := r.transaction(ctx, "create goal tx", "create goal commit", func(tx *sql.Tx) error {
		if e := insertGoal(ctx, tx, "create goal", id, g, now); e != nil {
			return e
		}
		if editor != nil {
			return stampGoalEditor(ctx, tx, id, g.TaskID, g.ProjectID, nil, *editor)
		}
		return nil
	})
	if e != nil {
		return SwarmGoal{}, e
	}
	return r.GetGoal(ctx, id)
}
func (r *Repository) GetGoal(ctx context.Context, id string) (SwarmGoal, error) {
	v, e := scanGoal(r.store.Reader.QueryRowContext(ctx, "SELECT "+goalColumns+" FROM swarm_goals WHERE id=?", id))
	return v, convertedError("get goal", e)
}
func (r *Repository) ListGoalsForTask(ctx context.Context, id string) ([]SwarmGoal, error) {
	return queryRows(ctx, r.store.Reader, "list task goals", "SELECT "+goalColumns+" FROM swarm_goals WHERE task_id=? ORDER BY order_idx,created_at", scanGoal, id)
}
func (r *Repository) ListGoalsForProject(ctx context.Context, id string) ([]SwarmGoal, error) {
	return queryRows(ctx, r.store.Reader, "list project goals", "SELECT "+goalColumns+" FROM swarm_goals WHERE project_id=? AND task_id IS NULL ORDER BY order_idx,created_at", scanGoal, id)
}
func (r *Repository) ListStandingGoals(ctx context.Context, id string) ([]SwarmGoal, error) {
	return queryRows(ctx, r.store.Reader, "list standing goals", "SELECT "+goalColumns+" FROM swarm_goals WHERE swarm_id=? AND kind='standing' AND task_id IS NULL AND project_id IS NULL ORDER BY order_idx,created_at", scanGoal, id)
}
func (r *Repository) UpdateGoal(ctx context.Context, id string, p GoalPatch) (SwarmGoal, error) {
	return r.updateGoal(ctx, id, p, false)
}

// UpdateGoalMaterializedVerdict accepts only Verdict as a trusted projection of
// an already captured source Value. Provenance, nullable patches and all other
// fields keep UpdateGoal's transaction and semantics.
func (r *Repository) UpdateGoalMaterializedVerdict(ctx context.Context, id string, p GoalPatch) (SwarmGoal, error) {
	return r.updateGoal(ctx, id, p, true)
}

func (r *Repository) updateGoal(ctx context.Context, id string, p GoalPatch, materializedVerdict bool) (SwarmGoal, error) {
	c, e := r.GetGoal(ctx, id)
	if e != nil {
		return c, e
	}
	var verdict *string
	if materializedVerdict && p.Verdict != nil {
		if *p.Verdict != nil {
			var text string
			text, e = materializedJSONText(**p.Verdict)
			verdict = &text
		}
	} else {
		verdict, e = patchedOptionalJSONText(p.Verdict, c.Verdict)
	}
	if e != nil {
		return SwarmGoal{}, e
	}
	now := chronotime.Now().RFC3339()
	e = r.transaction(ctx, "update goal tx", "update goal commit", func(tx *sql.Tx) error {
		_, e := txExec(ctx, tx, "update goal", `UPDATE swarm_goals SET title=?,description=?,metric=?,comparator=?,target_value=?,block_value=?,verify_cmd=?,max_retries=?,blocking=?,status=?,verdict_json=?,iterations=?,order_idx=?,updated_at=? WHERE id=?`, pick(p.Title, c.Title), pick(p.Description, c.Description), pick(p.Metric, c.Metric), pick(p.Comparator, c.Comparator), pick(p.TargetValue, c.TargetValue), pick(p.BlockValue, c.BlockValue), pick(p.VerifyCmd, c.VerifyCmd), pick(p.MaxRetries, c.MaxRetries), pick(p.Blocking, c.Blocking), pick(p.Status, c.Status), verdict, pick(p.Iterations, c.Iterations), pick(p.OrderIdx, c.OrderIdx), now, id)
		if e != nil {
			return e
		}
		if p.UpdatedBy != nil {
			var swarm *string
			if c.TaskID == nil && c.ProjectID == nil {
				swarm = &c.SwarmID
			}
			return stampGoalEditor(ctx, tx, id, c.TaskID, c.ProjectID, swarm, *p.UpdatedBy)
		}
		return nil
	})
	if e != nil {
		return SwarmGoal{}, e
	}
	return r.GetGoal(ctx, id)
}
func (r *Repository) ReplaceStandingGoals(ctx context.Context, id string, goals []NewGoal) ([]SwarmGoal, error) {
	return r.ReplaceStandingGoalsBy(ctx, id, goals, nil)
}
func (r *Repository) ReplaceStandingGoalsBy(ctx context.Context, id string, goals []NewGoal, editor *string) ([]SwarmGoal, error) {
	e := r.transaction(ctx, "standing goals tx", "standing goals commit", func(tx *sql.Tx) error {
		if _, e := txExec(ctx, tx, "clear standing goals", "DELETE FROM swarm_goals WHERE swarm_id=? AND kind='standing' AND task_id IS NULL AND project_id IS NULL", id); e != nil {
			return e
		}
		now := chronotime.Now().RFC3339()
		for _, g := range goals {
			g.SwarmID = id
			g.ProjectID = nil
			g.TaskID = nil
			g.Kind = "standing"
			if e := insertGoal(ctx, tx, "insert standing goal", core.NewID(), g, now); e != nil {
				return e
			}
		}
		if editor != nil {
			return stampPromptEditor(ctx, tx, PromptSwarm, id, *editor, now)
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return r.ListStandingGoals(ctx, id)
}
func (r *Repository) DeleteGoal(ctx context.Context, id string) error {
	_, e := r.exec(ctx, "delete goal", "DELETE FROM swarm_goals WHERE id=?", id)
	return e
}
