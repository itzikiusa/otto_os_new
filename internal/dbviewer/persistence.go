package dbviewer

import (
	"context"
	"fmt"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

func (s *Service) ListSaved(ctx context.Context, ws string) ([]SavedQuery, error) {
	return s.repository.ListSaved(ctx, ws)
}
func (s *Service) ListSavedForUser(ctx context.Context, ws, user string) ([]SavedQuery, error) {
	rows, e := s.repository.ListSavedForUser(ctx, ws, user)
	if e != nil {
		return nil, e
	}
	visible := []SavedQuery{}
	for _, row := range rows {
		if row.ConnectionID != nil && s.Authorize(ctx, *row.ConnectionID, user, nil, "db_query") != nil {
			continue
		}
		visible = append(visible, row)
	}
	return visible, nil
}
func (s *Service) CreateSaved(ctx context.Context, input NewSavedQuery) (SavedQuery, error) {
	if input.ConnectionID != nil {
		if e := s.Authorize(ctx, *input.ConnectionID, input.CreatedBy, nil, "db_query"); e != nil {
			return SavedQuery{}, e
		}
	}
	return s.repository.CreateSaved(ctx, input)
}
func (s *Service) GetSaved(ctx context.Context, id string) (SavedQuery, error) {
	return s.repository.GetSaved(ctx, id)
}
func (s *Service) UpdateSaved(ctx context.Context, id string, name, statement *string) (SavedQuery, error) {
	return s.repository.UpdateSaved(ctx, id, name, statement)
}
func (s *Service) DeleteSaved(ctx context.Context, id string) error {
	return s.repository.DeleteSaved(ctx, id)
}
func (s *Service) ListHistory(ctx context.Context, id string, limit int64) ([]HistoryEntry, error) {
	return s.repository.ListHistory(ctx, id, limit)
}
func (s *Service) ListVisibleConnections(ctx context.Context, workspaceID string) ([]connectionsrepo.Connection, error) {
	return s.connections.ListVisible(ctx, workspaceID)
}
func (s *Service) ListMergedHistory(ctx context.Context, connIDs []string, userID string, isRoot bool, search, beforeCreatedAt, beforeID *string, limit int64) ([]HistoryEntry, bool, error) {
	return s.repository.ListMergedHistory(ctx, connIDs, userID, isRoot, search, beforeCreatedAt, beforeID, limit)
}
func (s *Service) ListHistoryForUser(ctx context.Context, id, user string, limit int64) ([]HistoryEntry, error) {
	if e := s.Authorize(ctx, id, user, nil, "db_query"); e != nil {
		return nil, e
	}
	return s.repository.ListHistoryForUser(ctx, id, user, limit)
}
func (s *Service) GetHistory(ctx context.Context, connection, user, id string, isRoot bool) (HistoryEntry, error) {
	if e := s.Authorize(ctx, connection, user, nil, "db_query"); e != nil {
		return HistoryEntry{}, e
	}
	row, e := s.repository.GetHistory(ctx, id)
	if e != nil {
		return row, e
	}
	if row.ConnectionID != connection || !isRoot && (row.UserID == nil || *row.UserID != user) {
		return HistoryEntry{}, core.Error{Kind: core.NotFound, Detail: "history entry " + id}
	}
	return row, nil
}
func (s *Service) ListDashboards(ctx context.Context, ws string) ([]Dashboard, error) {
	return s.repository.ListDashboards(ctx, ws)
}
func (s *Service) ListDashboardsForUser(ctx context.Context, ws, user string) ([]Dashboard, error) {
	return s.repository.ListDashboardsForUser(ctx, ws, user)
}
func (s *Service) GetDashboard(ctx context.Context, id string) (Dashboard, error) {
	return s.repository.GetDashboard(ctx, id)
}
func (s *Service) CreateDashboard(ctx context.Context, ws, name, user string) (Dashboard, error) {
	return s.repository.CreateDashboard(ctx, ws, name, user)
}
func (s *Service) UpdateDashboard(ctx context.Context, id string, patch DashboardPatch) (Dashboard, error) {
	return s.repository.UpdateDashboard(ctx, id, patch)
}
func (s *Service) DeleteDashboard(ctx context.Context, id string) error {
	return s.repository.DeleteDashboard(ctx, id)
}
func (s *Service) ListWidgets(ctx context.Context, ws string) ([]Widget, error) {
	return s.repository.ListWidgets(ctx, ws)
}
func (s *Service) ListWidgetsForUser(ctx context.Context, ws, user string) ([]Widget, error) {
	rows, e := s.repository.ListWidgetsForUser(ctx, ws, user)
	if e != nil {
		return nil, e
	}
	visible := []Widget{}
	for _, row := range rows {
		if s.Authorize(ctx, row.ConnectionID, user, nil, "db_query") == nil {
			visible = append(visible, row)
		}
	}
	return visible, nil
}
func (s *Service) GetWidget(ctx context.Context, id string) (Widget, error) {
	return s.repository.GetWidget(ctx, id)
}
func (s *Service) ensureDashboardInWorkspace(ctx context.Context, ws, id string) error {
	owner, e := s.repository.DashboardWorkspace(ctx, id)
	if e != nil {
		return e
	}
	if owner == nil || *owner != ws {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("dashboard '%s' does not exist in this workspace", id)}
	}
	return nil
}
func (s *Service) ensureWidgetStatementReads(ctx context.Context, id, statement string) error {
	c, e := s.connections.Get(ctx, id)
	if e != nil {
		return e
	}
	engine, ok := engineForKind(c.Kind)
	if !ok {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("connection '%s' is not a queryable database (kind %s)", c.Name, c.Kind.String())}
	}
	if e = EnsureReadOnlyRequest(ctx, s.parser, engine, statement); e != nil {
		return core.Error{Kind: core.Invalid, Detail: "widgets must be read-only queries — " + e.Error()}
	}
	return nil
}
func (s *Service) CreateWidget(ctx context.Context, input NewWidget) (Widget, error) {
	if e := s.Authorize(ctx, input.ConnectionID, input.CreatedBy, nil, "db_query"); e != nil {
		return Widget{}, e
	}
	if e := s.ensureWidgetStatementReads(ctx, input.ConnectionID, input.Statement); e != nil {
		return Widget{}, e
	}
	if input.DashboardID != nil {
		if e := s.ensureDashboardInWorkspace(ctx, input.WorkspaceID, *input.DashboardID); e != nil {
			return Widget{}, e
		}
	}
	return s.repository.CreateWidget(ctx, input)
}
func (s *Service) UpdateWidget(ctx context.Context, id string, patch WidgetPatch) (Widget, error) {
	if patch.Statement != nil || patch.DashboardID != nil && *patch.DashboardID != nil {
		widget, e := s.repository.GetWidget(ctx, id)
		if e != nil {
			return Widget{}, e
		}
		if patch.Statement != nil {
			if e = s.ensureWidgetStatementReads(ctx, widget.ConnectionID, *patch.Statement); e != nil {
				return Widget{}, e
			}
		}
		if patch.DashboardID != nil && *patch.DashboardID != nil {
			if e = s.ensureDashboardInWorkspace(ctx, widget.WorkspaceID, **patch.DashboardID); e != nil {
				return Widget{}, e
			}
		}
	}
	return s.repository.UpdateWidget(ctx, id, patch)
}
func (s *Service) DeleteWidget(ctx context.Context, id string) error {
	return s.repository.DeleteWidget(ctx, id)
}
func (s *Service) RunWidget(ctx context.Context, id, user string) (model.QueryResult, error) {
	widget, e := s.repository.GetWidget(ctx, id)
	if e != nil {
		return model.QueryResult{}, e
	}
	rows := uint64(5000)
	return s.Run(ctx, widget.ConnectionID, user, model.QueryRequest{Statement: widget.Statement, MaxRows: &rows, ReadOnly: true})
}
