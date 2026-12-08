package swarmrepo

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func (r *Repository) CreateMessage(ctx context.Context, m NewMessage) (SwarmMessage, error) {
	return r.createMessage(ctx, m, false)
}

// CreateMessageMaterializedMeta accepts only Meta as an already captured source
// Value projection. Message scope, addressing and insertion remain unchanged.
func (r *Repository) CreateMessageMaterializedMeta(ctx context.Context, m NewMessage) (SwarmMessage, error) {
	return r.createMessage(ctx, m, true)
}

func (r *Repository) createMessage(ctx context.Context, m NewMessage, materializedMeta bool) (SwarmMessage, error) {
	id := core.NewID()
	var meta string
	var e error
	if materializedMeta {
		meta, e = materializedJSONText(m.Meta)
	} else {
		meta, e = jsonText(m.Meta)
	}
	if e != nil {
		return SwarmMessage{}, e
	}
	_, e = r.exec(ctx, "create message", `INSERT INTO swarm_messages(id,swarm_id,workspace_id,project_id,task_id,run_id,author_agent_id,author_user_id,to_agent_id,kind,body,meta_json,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, m.SwarmID, m.WorkspaceID, m.ProjectID, m.TaskID, m.RunID, m.AuthorAgentID, m.AuthorUserID, m.ToAgentID, m.Kind, m.Body, meta, chronotime.Now().RFC3339())
	if e != nil {
		return SwarmMessage{}, e
	}
	return r.GetMessage(ctx, id)
}
func (r *Repository) GetMessage(ctx context.Context, id string) (SwarmMessage, error) {
	v, e := scanMessage(r.store.Reader.QueryRowContext(ctx, "SELECT "+messageColumns+" FROM swarm_messages WHERE id=?", id))
	return v, convertedError("get message", e)
}
func (r *Repository) ListBoard(ctx context.Context, swarm string, project, task *string, limit int64) ([]SwarmMessage, error) {
	q := "SELECT " + messageColumns + " FROM swarm_messages WHERE swarm_id=?"
	args := []any{swarm}
	if project != nil {
		q += " AND project_id=?"
		args = append(args, *project)
	}
	if task != nil {
		q += " AND task_id=?"
		args = append(args, *task)
	}
	args = append(args, limit)
	return queryRows(ctx, r.store.Reader, "list board", q+" ORDER BY created_at DESC LIMIT ?", scanMessage, args...)
}
func (r *Repository) BoardForAgent(ctx context.Context, swarm, agent string, limit int64) ([]SwarmMessage, error) {
	return queryRows(ctx, r.store.Reader, "board for agent", "SELECT "+messageColumns+" FROM swarm_messages WHERE swarm_id=? AND(to_agent_id IS NULL OR to_agent_id=?) ORDER BY created_at DESC LIMIT ?", scanMessage, swarm, agent, limit)
}
func (r *Repository) ClearProjectBoard(ctx context.Context, id string) (uint64, uint64, error) {
	var tasks, messages int64
	e := r.transaction(ctx, "clear project begin", "clear project commit", func(tx *sql.Tx) error {
		if _, e := txExec(ctx, tx, "clear project task goals", "DELETE FROM swarm_goals WHERE task_id IN(SELECT id FROM swarm_tasks WHERE project_id=?)", id); e != nil {
			return e
		}
		var e error
		tasks, e = txExec(ctx, tx, "clear project tasks", "DELETE FROM swarm_tasks WHERE project_id=?", id)
		if e != nil {
			return e
		}
		messages, e = txExec(ctx, tx, "clear project messages", "DELETE FROM swarm_messages WHERE project_id=?", id)
		return e
	})
	return uint64(tasks), uint64(messages), e
}
