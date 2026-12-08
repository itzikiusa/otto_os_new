package apiclient

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
)

func scanAutomation(row scanner) (Automation, error) {
	var a Automation
	var created string
	var steps string
	err := row.Scan(&a.ID, &a.WorkspaceID, &a.Name, &steps, &created)
	if err == nil {
		a.CreatedAt, err = chronotime.ParseRFC3339(created)
	}
	a.Steps = decodeValue(steps)
	return a, err
}

const automationColumns = "id,workspace_id,name,steps_json,created_at"

func (r *Repository) GetAutomation(ctx context.Context, wid, id string) (Automation, error) {
	a, e := scanAutomation(r.store.Reader.QueryRowContext(ctx, "SELECT "+automationColumns+" FROM api_automations WHERE workspace_id=? AND id=?", wid, id))
	if e != nil {
		return a, repoError("api automation", e)
	}
	return a, nil
}
func (r *Repository) ListAutomations(ctx context.Context, wid string) ([]Automation, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+automationColumns+" FROM api_automations WHERE workspace_id=? ORDER BY name", wid)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Automation{}
	for rows.Next() {
		a, e := scanAutomation(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
func (r *Repository) SaveAutomation(ctx context.Context, wid, id string, in UpsertAutomation) (Automation, error) {
	create := id == ""
	if create {
		id = core.NewID()
	} else {
		if _, e := r.GetAutomation(ctx, wid, id); e != nil {
			return Automation{}, e
		}
	}
	if create && strings.TrimSpace(in.Name) == "" {
		return Automation{}, invalid("automation name must not be empty")
	}
	if in.Steps == nil {
		in.Steps = []any{}
	}
	now := chronotime.Now().RFC3339()
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if create {
			_, e := tx.ExecContext(ctx, "INSERT INTO api_automations(id,workspace_id,name,steps_json,created_at,updated_at) VALUES(?,?,?,?,?,?)", id, wid, strings.TrimSpace(in.Name), jsonText(in.Steps), now, now)
			return e
		}
		_, e := tx.ExecContext(ctx, "UPDATE api_automations SET name=?,steps_json=?,updated_at=? WHERE workspace_id=? AND id=?", strings.TrimSpace(in.Name), jsonText(in.Steps), now, wid, id)
		return e
	})
	if e != nil {
		return Automation{}, repoError("save api automation", e)
	}
	return r.GetAutomation(ctx, wid, id)
}
func (r *Repository) DeleteAutomation(ctx context.Context, wid, id string) error {
	if _, e := r.GetAutomation(ctx, wid, id); e != nil {
		return e
	}
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "DELETE FROM api_automations WHERE workspace_id=? AND id=?", wid, id)
		return e
	})
}
