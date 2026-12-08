package dbviewer

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"otto/internal/core"
	"otto/internal/serdejson"
)

func repositoryJSON(raw json.RawMessage) (string, error) {
	if raw == nil {
		return "null", nil
	}
	v, e := serdejson.ParseValue(raw)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(v))
	decoder.UseNumber()
	if e = decoder.Decode(&value); e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
	}
	materialized, e := json.Marshal(value)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
	}
	return string(materialized), nil
}
func optionalJSON(raw *json.RawMessage) (any, error) {
	if raw == nil {
		return nil, nil
	}
	return repositoryJSON(*raw)
}
func parseColumn(raw string) (json.RawMessage, error) {
	v, e := repositoryJSON(json.RawMessage(raw))
	return json.RawMessage(v), e
}

const dashboardColumns = `id,workspace_id,name,layout_json,refresh_secs,created_by,created_at,updated_at`

func scanDashboard(row rowScanner) (v Dashboard, err error) {
	var layout, created, updated string
	if err = row.Scan(&v.ID, &v.WorkspaceID, &v.Name, &layout, &v.RefreshSecs, &v.CreatedBy, &created, &updated); err != nil {
		return
	}
	if v.Layout, err = parseColumn(layout); err != nil {
		return
	}
	if v.CreatedAt, err = repositoryTime(created); err != nil {
		return
	}
	v.UpdatedAt, err = repositoryTime(updated)
	return
}
func (r *Repository) CreateDashboard(ctx context.Context, ws, name, user string) (Dashboard, error) {
	id, now := core.NewID(), repositoryNow()
	_, e := r.pool.Writer.ExecContext(ctx, `INSERT INTO db_dashboards(id,workspace_id,name,layout_json,refresh_secs,created_by,created_at,updated_at)VALUES(?,?,?,'[]',NULL,?,?,?)`, id, ws, name, user, now, now)
	if e != nil {
		return Dashboard{}, repositoryError("create dashboard", e)
	}
	return r.GetDashboard(ctx, id)
}
func (r *Repository) GetDashboard(ctx context.Context, id string) (Dashboard, error) {
	v, e := scanDashboard(r.pool.Reader.QueryRowContext(ctx, `SELECT `+dashboardColumns+` FROM db_dashboards WHERE id=?`, id))
	return v, repositoryError("get dashboard", e)
}
func (r *Repository) ListDashboards(ctx context.Context, ws string) ([]Dashboard, error) {
	return r.listDashboards(ctx, `workspace_id=?`, []any{ws}, "list dashboards")
}
func (r *Repository) ListDashboardsForUser(ctx context.Context, ws, user string) ([]Dashboard, error) {
	return r.listDashboards(ctx, `workspace_id=? AND created_by=?`, []any{ws, user}, "list dashboards for user")
}
func (r *Repository) listDashboards(ctx context.Context, where string, args []any, label string) ([]Dashboard, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, `SELECT `+dashboardColumns+` FROM db_dashboards WHERE `+where+` ORDER BY name`, args...)
	if e != nil {
		return nil, repositoryError(label, e)
	}
	defer rows.Close()
	out := []Dashboard{}
	for rows.Next() {
		v, e := scanDashboard(rows)
		if e != nil {
			return nil, repositoryError(label, e)
		}
		out = append(out, v)
	}
	return out, repositoryError(label, rows.Err())
}
func (r *Repository) UpdateDashboard(ctx context.Context, id string, p DashboardPatch) (Dashboard, error) {
	layout, e := optionalJSON(p.Layout)
	if e != nil {
		return Dashboard{}, e
	}
	var refresh *int64
	if p.RefreshSecs != nil {
		refresh = *p.RefreshSecs
	}
	// Each omitted field reads its value at write time. A read/modify/write
	// implementation would overwrite an unrelated concurrent PATCH.
	_, e = r.pool.Writer.ExecContext(ctx, `UPDATE db_dashboards SET name=COALESCE(?,name),layout_json=COALESCE(?,layout_json),refresh_secs=CASE WHEN ? THEN ? ELSE refresh_secs END,updated_at=? WHERE id=?`, p.Name, layout, p.RefreshSecs != nil, refresh, repositoryNow(), id)
	if e != nil {
		return Dashboard{}, repositoryError("update dashboard", e)
	}
	return r.GetDashboard(ctx, id)
}
func (r *Repository) DeleteDashboard(ctx context.Context, id string) error {
	return r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, `DELETE FROM db_widgets WHERE dashboard_id=?`, id); e != nil {
			return repositoryError("delete dashboard widgets", e)
		}
		_, e := tx.ExecContext(ctx, `DELETE FROM db_dashboards WHERE id=?`, id)
		return repositoryError("delete dashboard", e)
	})
}
func (r *Repository) DashboardWorkspace(ctx context.Context, id string) (*string, error) {
	var ws string
	e := r.pool.Reader.QueryRowContext(ctx, `SELECT workspace_id FROM db_dashboards WHERE id=?`, id).Scan(&ws)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, repositoryError("dashboard workspace", e)
	}
	return &ws, nil
}

const widgetColumns = `id,workspace_id,dashboard_id,connection_id,title,statement,viz,mapping_json,options_json,created_by,created_at,updated_at`

func scanWidget(row rowScanner) (v Widget, err error) {
	var mapping, options, created, updated string
	if err = row.Scan(&v.ID, &v.WorkspaceID, &v.DashboardID, &v.ConnectionID, &v.Title, &v.Statement, &v.Viz, &mapping, &options, &v.CreatedBy, &created, &updated); err != nil {
		return
	}
	if v.Mapping, err = parseColumn(mapping); err != nil {
		return
	}
	if v.Options, err = parseColumn(options); err != nil {
		return
	}
	if v.CreatedAt, err = repositoryTime(created); err != nil {
		return
	}
	v.UpdatedAt, err = repositoryTime(updated)
	return
}
func (r *Repository) CreateWidget(ctx context.Context, w NewWidget) (Widget, error) {
	mapping, e := repositoryJSON(w.Mapping)
	if e != nil {
		return Widget{}, e
	}
	options, e := repositoryJSON(w.Options)
	if e != nil {
		return Widget{}, e
	}
	id, now := core.NewID(), repositoryNow()
	_, e = r.pool.Writer.ExecContext(ctx, `INSERT INTO db_widgets(id,workspace_id,dashboard_id,connection_id,title,statement,viz,mapping_json,options_json,created_by,created_at,updated_at)VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, id, w.WorkspaceID, w.DashboardID, w.ConnectionID, w.Title, w.Statement, w.Viz, mapping, options, w.CreatedBy, now, now)
	if e != nil {
		return Widget{}, repositoryError("create widget", e)
	}
	return r.GetWidget(ctx, id)
}
func (r *Repository) GetWidget(ctx context.Context, id string) (Widget, error) {
	v, e := scanWidget(r.pool.Reader.QueryRowContext(ctx, `SELECT `+widgetColumns+` FROM db_widgets WHERE id=?`, id))
	return v, repositoryError("get widget", e)
}
func (r *Repository) ListWidgets(ctx context.Context, ws string) ([]Widget, error) {
	return r.listWidgets(ctx, `workspace_id=?`, []any{ws}, "list widgets")
}
func (r *Repository) ListWidgetsForUser(ctx context.Context, ws, user string) ([]Widget, error) {
	return r.listWidgets(ctx, `workspace_id=? AND created_by=?`, []any{ws, user}, "list widgets for user")
}
func (r *Repository) listWidgets(ctx context.Context, where string, args []any, label string) ([]Widget, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, `SELECT `+widgetColumns+` FROM db_widgets WHERE `+where+` ORDER BY created_at`, args...)
	if e != nil {
		return nil, repositoryError(label, e)
	}
	defer rows.Close()
	out := []Widget{}
	for rows.Next() {
		v, e := scanWidget(rows)
		if e != nil {
			return nil, repositoryError(label, e)
		}
		out = append(out, v)
	}
	return out, repositoryError(label, rows.Err())
}
func (r *Repository) UpdateWidget(ctx context.Context, id string, p WidgetPatch) (Widget, error) {
	mapping, e := optionalJSON(p.Mapping)
	if e != nil {
		return Widget{}, e
	}
	options, e := optionalJSON(p.Options)
	if e != nil {
		return Widget{}, e
	}
	var dashboard *string
	if p.DashboardID != nil {
		dashboard = *p.DashboardID
	}
	_, e = r.pool.Writer.ExecContext(ctx, `UPDATE db_widgets SET dashboard_id=CASE WHEN ? THEN ? ELSE dashboard_id END,title=COALESCE(?,title),statement=COALESCE(?,statement),viz=COALESCE(?,viz),mapping_json=COALESCE(?,mapping_json),options_json=COALESCE(?,options_json),updated_at=? WHERE id=?`, p.DashboardID != nil, dashboard, p.Title, p.Statement, p.Viz, mapping, options, repositoryNow(), id)
	if e != nil {
		return Widget{}, repositoryError("update widget", e)
	}
	return r.GetWidget(ctx, id)
}
func (r *Repository) DeleteWidget(ctx context.Context, id string) error {
	_, e := r.pool.Writer.ExecContext(ctx, `DELETE FROM db_widgets WHERE id=?`, id)
	return repositoryError("delete widget", e)
}
