package activityrepo

import (
	"context"
	"database/sql"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/activitymodel"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
)

// Full Unicode lowercasing, including context-sensitive final sigma, matches
// Rust str::to_lowercase. This is not ASCII EqualFold or Unicode case-fold.
func NormalizeTitle(s string) string {
	return cases.Lower(language.Und).String(strings.Join(strings.Fields(s), " "))
}
func (r *Repo) ReplaceTasks(ctx context.Context, sid, workspace string, tasks []NewTask) ([]activitymodel.AgentTask, error) {
	now := chronotime.Now().RFC3339()
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		prior, e := tx.QueryContext(ctx, "SELECT id,ext_id,title,source FROM agent_tasks WHERE session_id=? ORDER BY position,id", sid)
		if e != nil {
			return dbError("tasks prior", e)
		}
		type existing struct {
			id           string
			ext          sql.NullString
			norm, source string
			matched      bool
		}
		rows := []existing{}
		for prior.Next() {
			var row existing
			var title string
			if e = prior.Scan(&row.id, &row.ext, &title, &row.source); e != nil {
				prior.Close()
				return dbError("tasks prior", e)
			}
			row.norm = NormalizeTitle(title)
			rows = append(rows, row)
		}
		e = prior.Err()
		prior.Close()
		if e != nil {
			return dbError("tasks prior", e)
		}
		for i, t := range tasks {
			hit := -1
			norm := NormalizeTitle(t.Title)
			for j, row := range rows {
				if !row.matched && ((t.ExtID != nil && row.ext.Valid && *t.ExtID == row.ext.String) || row.norm == norm) {
					hit = j
					break
				}
			}
			if hit >= 0 {
				rows[hit].matched = true
				_, e = tx.ExecContext(ctx, "UPDATE agent_tasks SET title=?,status=?,position=?,updated_at=?,ext_id=COALESCE(?,ext_id) WHERE id=?", t.Title, t.Status, i, now, t.ExtID, rows[hit].id)
				if e != nil {
					return dbError("update task", e)
				}
			} else {
				_, e = tx.ExecContext(ctx, "INSERT INTO agent_tasks(id,session_id,workspace_id,ext_id,title,status,position,created_at,updated_at,source) VALUES(?,?,?,?,?,?,?,?,?,'agent')", core.NewID(), sid, workspace, t.ExtID, t.Title, t.Status, i, now, now)
				if e != nil {
					return dbError("insert task", e)
				}
			}
		}
		tail := len(tasks)
		for _, row := range rows {
			if row.matched {
				continue
			}
			if row.source == "agent" {
				_, e = tx.ExecContext(ctx, "DELETE FROM agent_tasks WHERE id=?", row.id)
				if e != nil {
					return dbError("delete task", e)
				}
			} else {
				_, e = tx.ExecContext(ctx, "UPDATE agent_tasks SET position=? WHERE id=?", tail, row.id)
				if e != nil {
					return dbError("reposition task", e)
				}
				tail++
			}
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return r.ListTasks(ctx, sid)
}
func (r *Repo) UpsertTask(ctx context.Context, sid, workspace, ext string, title *string, status *activitymodel.TaskStatus) ([]activitymodel.AgentTask, error) {
	now := chronotime.Now().RFC3339()
	existing, e := r.ListTasks(ctx, sid)
	if e != nil {
		return nil, e
	}
	var byExt, byTitle *activitymodel.AgentTask
	for i := range existing {
		row := &existing[i]
		if byExt == nil && row.ExtID != nil && *row.ExtID == ext {
			byExt = row
		}
		if byTitle == nil && title != nil && row.ExtID == nil && NormalizeTitle(row.Title) == NormalizeTitle(*title) {
			byTitle = row
		}
	}
	hit := byExt
	if hit == nil {
		hit = byTitle
	}
	var statusArg any
	if status != nil {
		statusArg = string(*status)
	}
	if hit != nil {
		e = r.write(ctx, "update task", "UPDATE agent_tasks SET ext_id=?,title=COALESCE(?,title),status=COALESCE(?,status),updated_at=? WHERE id=?", ext, title, statusArg, now, hit.ID)
	} else {
		var position int64
		for _, row := range existing {
			position = max(position, row.Position+1)
		}
		name := "(task)"
		if title != nil {
			name = *title
		}
		state := activitymodel.TaskStatusPending
		if status != nil {
			state = *status
		}
		e = r.write(ctx, "insert task", "INSERT INTO agent_tasks(id,session_id,workspace_id,ext_id,title,status,position,created_at,updated_at,source) VALUES(?,?,?,?,?,?,?,?,?,'agent')", core.NewID(), sid, workspace, ext, name, state, position, now, now)
	}
	if e != nil {
		return nil, e
	}
	return r.ListTasks(ctx, sid)
}
func (r *Repo) InsertUserTask(ctx context.Context, sid, workspace, title string, description *string) (activitymodel.AgentTask, error) {
	var position int64
	if e := r.store.Reader.QueryRowContext(ctx, "SELECT COALESCE(MAX(position)+1,0) FROM agent_tasks WHERE session_id=?", sid).Scan(&position); e != nil {
		return activitymodel.AgentTask{}, dbError("task position", e)
	}
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "insert user task", "INSERT INTO agent_tasks(id,session_id,workspace_id,ext_id,title,status,position,created_at,updated_at,source,description,nudge_pending) VALUES(?,?,?,NULL,?,'pending',?,?,?,'user',?,1)", id, sid, workspace, title, position, now, now, description)
	if e != nil {
		return activitymodel.AgentTask{}, e
	}
	row, e := scanTask(r.store.Reader.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM agent_tasks WHERE id=?", id))
	return row, dbError("task", e)
}
func (r *Repo) PendingNudges(ctx context.Context, sid *string) ([]PendingNudge, error) {
	q := "SELECT id,session_id,workspace_id,title,description,created_at FROM agent_tasks WHERE nudge_pending=1"
	args := []any{}
	if sid != nil {
		q += " AND session_id=?"
		args = append(args, *sid)
	}
	q += " ORDER BY created_at,id"
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError("pending nudges", e)
	}
	defer rows.Close()
	out := []PendingNudge{}
	for rows.Next() {
		var row PendingNudge
		var description sql.NullString
		var created string
		if e = rows.Scan(&row.TaskID, &row.SessionID, &row.WorkspaceID, &row.Title, &description, &created); e != nil {
			return nil, dbError("pending nudges", e)
		}
		row.CreatedAt, e = timestamp(created)
		if e != nil {
			return nil, e
		}
		if description.Valid {
			row.Description = &description.String
		}
		out = append(out, row)
	}
	return out, dbError("pending nudges", rows.Err())
}
func (r *Repo) ClaimNudge(ctx context.Context, id string) (bool, error) {
	now := chronotime.Now().RFC3339()
	var changed int64
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, "UPDATE agent_tasks SET nudge_pending=0,nudged_at=?,updated_at=? WHERE id=? AND nudge_pending=1", now, now, id)
		if e == nil {
			changed, e = res.RowsAffected()
		}
		return e
	})
	return changed == 1, dbError("claim nudge", e)
}
func (r *Repo) UnclaimNudge(ctx context.Context, id string) error {
	return r.write(ctx, "unclaim nudge", "UPDATE agent_tasks SET nudge_pending=1,nudged_at=NULL WHERE id=?", id)
}
func (r *Repo) MarkNudged(ctx context.Context, id string) error {
	now := chronotime.Now().RFC3339()
	return r.write(ctx, "mark nudged", "UPDATE agent_tasks SET nudge_pending=0,nudged_at=?,updated_at=? WHERE id=?", now, now, id)
}
