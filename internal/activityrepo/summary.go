package activityrepo

import (
	"context"
	"database/sql"
	"otto/internal/activitymodel"
	"otto/internal/chronotime"
	"otto/internal/sessionmodel"
	"sort"
	"strings"
	"time"
)

func summaryTrailSQL(owner bool) string {
	sources := sessionmodel.BackgroundSources()
	for i, s := range sources {
		sources[i] = "'" + s + "'"
	}
	scoped := ""
	if owner {
		scoped = "AND s.created_by=? "
	}
	return "SELECT s.id,(SELECT MAX(tr.ts) FROM agent_trail tr WHERE tr.session_id=s.id) FROM sessions s WHERE s.workspace_id=? " + scoped + "AND s.archived=0 AND (s.kind<>'agent' OR s.source IS NULL OR s.source NOT IN (" + strings.Join(sources, ",") + ") OR s.source='channel')"
}
func (r *Repo) WorkspaceSummary(ctx context.Context, workspace string) ([]activitymodel.SessionActivitySummary, error) {
	return r.summary(ctx, workspace, nil)
}
func (r *Repo) WorkspaceSummaryForUser(ctx context.Context, workspace, user string) ([]activitymodel.SessionActivitySummary, error) {
	return r.summary(ctx, workspace, &user)
}
func (r *Repo) summary(ctx context.Context, workspace string, user *string) ([]activitymodel.SessionActivitySummary, error) {
	q := "SELECT session_id,status,title FROM agent_tasks WHERE workspace_id=? ORDER BY session_id,position"
	args := []any{workspace}
	label := "summary tasks"
	if user != nil {
		q = "SELECT t.session_id,t.status,t.title FROM agent_tasks t JOIN sessions s ON s.id=t.session_id WHERE t.workspace_id=? AND s.created_by=? ORDER BY t.session_id,t.position"
		args = append(args, *user)
		label = "summary tasks (user)"
	}
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	values := map[string]*activitymodel.SessionActivitySummary{}
	entry := func(id string) *activitymodel.SessionActivitySummary {
		row := values[id]
		if row == nil {
			row = &activitymodel.SessionActivitySummary{SessionID: id}
			values[id] = row
		}
		return row
	}
	for rows.Next() {
		var id, status, title string
		if e = rows.Scan(&id, &status, &title); e != nil {
			rows.Close()
			return nil, dbError(label, e)
		}
		row := entry(id)
		row.Total++
		if status == "completed" {
			row.Done++
		}
		if status == "in_progress" && row.InProgress == nil {
			copy := title
			row.InProgress = &copy
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, dbError(label, e)
	}
	label = "summary trail"
	if user != nil {
		label = "summary trail (user)"
	}
	rows, e = r.store.Reader.QueryContext(ctx, summaryTrailSQL(user != nil), args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var last sql.NullString
		if e = rows.Scan(&id, &last); e != nil {
			return nil, dbError(label, e)
		}
		if !last.Valid {
			continue
		}
		t, e := timestamp(last.String)
		if e != nil {
			return nil, e
		}
		entry(id).LastTS = &t
	}
	if e = rows.Err(); e != nil {
		return nil, dbError(label, e)
	}
	ids := []string{}
	for id := range values {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]activitymodel.SessionActivitySummary, 0, len(ids))
	for _, id := range ids {
		out = append(out, *values[id])
	}
	return out, nil
}
func (r *Repo) PruneTrail(ctx context.Context, keep int64, since *chronotime.Time) (uint64, error) {
	keep = max(keep, 0)
	q := "SELECT session_id FROM agent_trail GROUP BY session_id HAVING COUNT(*)>?"
	args := []any{keep}
	if since != nil {
		q = "SELECT DISTINCT session_id FROM agent_trail INDEXED BY idx_agent_trail_ts WHERE ts>=?"
		args = []any{since.RFC3339()}
	}
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return 0, dbError("prune trail: sessions", e)
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			rows.Close()
			return 0, dbError("prune trail: sessions", e)
		}
		ids = append(ids, id)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return 0, dbError("prune trail: sessions", e)
	}
	var total uint64
	for _, id := range ids {
		var ts, boundary string
		e = r.store.Reader.QueryRowContext(ctx, "SELECT ts,id FROM agent_trail WHERE session_id=? ORDER BY ts DESC,id DESC LIMIT 1 OFFSET ?", id, keep).Scan(&ts, &boundary)
		if e == sql.ErrNoRows {
			continue
		}
		if e != nil {
			return total, dbError("prune trail: boundary", e)
		}
		for {
			var changed int64
			e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
				res, e := tx.ExecContext(ctx, "DELETE FROM agent_trail WHERE rowid IN (SELECT rowid FROM agent_trail WHERE session_id=? AND (ts,id)<=(?,?) LIMIT 500)", id, ts, boundary)
				if e == nil {
					changed, e = res.RowsAffected()
				}
				return e
			})
			if e != nil {
				return total, dbError("prune trail", e)
			}
			total += uint64(changed)
			if changed < 500 {
				break
			}
			timer := time.NewTimer(25 * time.Millisecond)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return total, ctx.Err()
			}
			timer.Stop()
		}
	}
	return total, nil
}
