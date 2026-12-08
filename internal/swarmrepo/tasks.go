package swarmrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"sort"
	"strings"
	"time"
)

func (r *Repository) ListTasks(ctx context.Context, project string) ([]SwarmTask, error) {
	return queryRows(ctx, r.store.Reader, "list tasks", "SELECT "+taskColumns+" FROM swarm_tasks WHERE project_id=? ORDER BY order_idx,created_at", scanTask, project)
}
func (r *Repository) ListTasksForSwarm(ctx context.Context, swarm string) ([]SwarmTask, error) {
	return queryRows(ctx, r.store.Reader, "list swarm tasks", "SELECT "+taskColumns+" FROM swarm_tasks WHERE swarm_id=? ORDER BY order_idx,created_at", scanTask, swarm)
}
func (r *Repository) CountTasks(ctx context.Context, swarm string) (int64, error) {
	var n int64
	e := r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM swarm_tasks WHERE swarm_id=?", swarm).Scan(&n)
	return n, convertedError("count swarm tasks", e)
}
func (r *Repository) GetTask(ctx context.Context, id string) (SwarmTask, error) {
	v, e := scanTask(r.store.Reader.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM swarm_tasks WHERE id=?", id))
	return v, convertedError("get task", e)
}
func (r *Repository) CreateTask(ctx context.Context, t NewTask) (SwarmTask, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	deps, e := jsonText(t.DependsOn)
	if e != nil {
		return SwarmTask{}, e
	}
	labels, e := jsonText(t.Labels)
	if e != nil {
		return SwarmTask{}, e
	}
	_, e = r.exec(ctx, "create task", `INSERT INTO swarm_tasks(id,project_id,swarm_id,workspace_id,title,description,assignee_agent_id,status,priority,parent_task_id,depends_on_json,labels_json,delegated,order_idx,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,0,?,?,?,?)`, id, t.ProjectID, t.SwarmID, t.WorkspaceID, t.Title, t.Description, t.AssigneeAgentID, t.Status, t.Priority, t.ParentTaskID, deps, labels, t.OrderIdx, t.CreatedBy, now, now)
	if e != nil {
		return SwarmTask{}, e
	}
	return r.GetTask(ctx, id)
}
func (r *Repository) UpdateTask(ctx context.Context, id string, p TaskPatch) (SwarmTask, error) {
	c, e := r.GetTask(ctx, id)
	if e != nil {
		return c, e
	}
	deps, e := patchedJSONText(p.DependsOn, c.DependsOn)
	if e != nil {
		return SwarmTask{}, e
	}
	labels, e := patchedJSONText(p.Labels, c.Labels)
	if e != nil {
		return SwarmTask{}, e
	}
	now := chronotime.Now().RFC3339()
	_, e = r.exec(ctx, "update task", `UPDATE swarm_tasks SET title=?,description=?,assignee_agent_id=?,status=?,priority=?,depends_on_json=?,labels_json=?,result_ref=?,delegated=?,order_idx=?,updated_at=?,prompt_updated_by=COALESCE(?,prompt_updated_by),prompt_updated_at=CASE WHEN ? IS NULL THEN prompt_updated_at ELSE ? END WHERE id=?`, pick(p.Title, c.Title), pick(p.Description, c.Description), pick(p.AssigneeAgentID, c.AssigneeAgentID), pick(p.Status, c.Status), pick(p.Priority, c.Priority), deps, labels, pick(p.ResultRef, c.ResultRef), pick(p.Delegated, c.Delegated), pick(p.OrderIdx, c.OrderIdx), now, p.PromptUpdatedBy, p.PromptUpdatedBy, now, id)
	if e != nil {
		return SwarmTask{}, e
	}
	return r.GetTask(ctx, id)
}
func (r *Repository) SetTaskStatusIf(ctx context.Context, id string, expected []string, status string) (bool, error) {
	if len(expected) == 0 {
		expected = []string{""}
	}
	args := []any{status, chronotime.Now().RFC3339(), id}
	for _, s := range expected {
		args = append(args, s)
	}
	n, e := r.exec(ctx, "set task status if", "UPDATE swarm_tasks SET status=?,updated_at=? WHERE id=? AND status IN ("+strings.TrimSuffix(strings.Repeat("?,", len(expected)), ",")+")", args...)
	return n > 0, e
}
func (r *Repository) ClaimTask(ctx context.Context, id string, assignee *string) (bool, error) {
	n, e := r.exec(ctx, "claim task", `UPDATE swarm_tasks SET status='in_progress',assignee_agent_id=COALESCE(assignee_agent_id,?),updated_at=? WHERE id=? AND status='todo'`, assignee, chronotime.Now().RFC3339(), id)
	return n == 1, e
}
func (r *Repository) RefundTaskAttempt(ctx context.Context, id string) error {
	_, e := r.exec(ctx, "refund task attempt", "UPDATE swarm_tasks SET attempts=MAX(attempts-1,0),updated_at=? WHERE id=?", chronotime.Now().RFC3339(), id)
	return e
}
func (r *Repository) BumpTaskAttempt(ctx context.Context, id string) (int64, error) {
	_, e := r.exec(ctx, "bump task attempt", "UPDATE swarm_tasks SET attempts=attempts+1,updated_at=? WHERE id=?", chronotime.Now().RFC3339(), id)
	if e != nil {
		return 0, e
	}
	var n int64
	e = r.store.Reader.QueryRowContext(ctx, "SELECT attempts FROM swarm_tasks WHERE id=?", id).Scan(&n)
	return n, convertedError("get task attempts", e)
}
func (r *Repository) DeleteTask(ctx context.Context, id string) error {
	return r.transaction(ctx, "delete task begin", "delete task commit", func(tx *sql.Tx) error {
		if _, e := txExec(ctx, tx, "delete task goals", "DELETE FROM swarm_goals WHERE task_id=?", id); e != nil {
			return e
		}
		_, e := txExec(ctx, tx, "delete task", "DELETE FROM swarm_tasks WHERE id=?", id)
		return e
	})
}
func (r *Repository) UserExists(ctx context.Context, id string) (bool, error) {
	var n int
	e := r.store.Reader.QueryRowContext(ctx, "SELECT 1 FROM users WHERE id=?", id).Scan(&n)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	return e == nil, convertedError("user exists", e)
}
func (r *Repository) SetTaskPromptEditor(ctx context.Context, id, user string) error {
	_, e := r.exec(ctx, "set task prompt editor", "UPDATE swarm_tasks SET prompt_updated_by=?,prompt_updated_at=? WHERE id=?", user, chronotime.Now().RFC3339(), id)
	return e
}
func (r *Repository) SetGoalEditor(ctx context.Context, id, user string) error {
	_, e := r.exec(ctx, "set goal editor", "UPDATE swarm_goals SET updated_by=? WHERE id=?", user, id)
	return e
}
func (r *Repository) PromptEdit(ctx context.Context, scope PromptScope, id string) (*PromptEdit, error) {
	query := "SELECT prompt_updated_by,COALESCE(prompt_updated_at,updated_at) FROM swarm_tasks WHERE id=?"
	switch scope {
	case PromptProject:
		query = "SELECT prompt_updated_by,prompt_updated_at FROM swarm_projects WHERE id=?"
	case PromptSwarm:
		query = "SELECT prompt_updated_by,prompt_updated_at FROM swarms WHERE id=?"
	}
	var who, at *string
	e := r.store.Reader.QueryRowContext(ctx, query, id).Scan(&who, &at)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, convertedError("prompt editor", e)
	}
	if who == nil || *who == "" {
		return nil, nil
	}
	stamp, _ := chronotime.FromTime(time.Date(chronotime.MinYear, 1, 1, 0, 0, 0, 0, time.UTC))
	if at != nil {
		if v, e := chronotime.ParseRFC3339(*at); e == nil {
			stamp = v
		}
	}
	return &PromptEdit{UserID: *who, At: stamp}, nil
}
func (r *Repository) TaskPromptEditor(ctx context.Context, id string) (*string, error) {
	var who *string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT prompt_updated_by FROM swarm_tasks WHERE id=?", id).Scan(&who)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, convertedError("task prompt editor", e)
	}
	if who != nil && *who == "" {
		who = nil
	}
	return who, nil
}
func (r *Repository) ReadyTasks(ctx context.Context, swarm string) ([]SwarmTask, error) {
	todo, e := queryRows(ctx, r.store.Reader, "ready tasks", "SELECT "+taskColumns+" FROM swarm_tasks WHERE swarm_id=? AND status='todo' ORDER BY order_idx,created_at", scanTask, swarm)
	if e != nil {
		return nil, e
	}
	dependencies := make([][]string, len(todo))
	has := false
	for i, t := range todo {
		v, e := orderedjson.Decode(t.DependsOn)
		if e != nil {
			return nil, e
		}
		if a, ok := v.([]any); ok {
			for _, d := range a {
				if s, ok := d.(string); ok {
					dependencies[i] = append(dependencies[i], s)
					has = true
				}
			}
		}
	}
	done := map[string]struct{}{}
	if has {
		ids, e := queryRows(ctx, r.store.Reader, "ready tasks deps", "SELECT id FROM swarm_tasks WHERE swarm_id=? AND status='done'", func(s scanner) (string, error) { var id string; e := s.Scan(&id); return id, e }, swarm)
		if e != nil {
			return nil, e
		}
		for _, id := range ids {
			done[id] = struct{}{}
		}
	}
	ready := make([]SwarmTask, 0, len(todo))
	for i, t := range todo {
		ok := true
		for _, d := range dependencies[i] {
			if _, exists := done[d]; !exists {
				ok = false
				break
			}
		}
		if ok {
			ready = append(ready, t)
		}
	}
	rank := func(p string) int {
		switch p {
		case "urgent":
			return 0
		case "high":
			return 1
		case "medium":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(ready, func(i, j int) bool {
		a, b := ready[i], ready[j]
		if rank(a.Priority) != rank(b.Priority) {
			return rank(a.Priority) < rank(b.Priority)
		}
		return a.OrderIdx < b.OrderIdx
	})
	return ready, nil
}
func (r *Repository) ChildrenComplete(ctx context.Context, parent string) (bool, error) {
	statuses, e := queryRows(ctx, r.store.Reader, "children complete", "SELECT status FROM swarm_tasks WHERE parent_task_id=?", func(s scanner) (string, error) { var status string; e := s.Scan(&status); return status, e }, parent)
	if e != nil {
		return false, e
	}
	if len(statuses) == 0 {
		return false, nil
	}
	for _, s := range statuses {
		if s != "done" && s != "cancelled" {
			return false, nil
		}
	}
	return true, nil
}
