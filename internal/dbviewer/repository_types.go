// Package dbviewer implements the database explorer service and its feature-owned
// persistence. Native engine operations and HTTP admission are separate boundaries.
package dbviewer

import (
	"encoding/json"
	"otto/internal/chronotime"
)

const HistoryPreviewChars int64 = 16 * 1024

type SavedQuery struct {
	ID           string          `json:"id"`
	WorkspaceID  string          `json:"workspace_id"`
	ConnectionID *string         `json:"connection_id"`
	Name         string          `json:"name"`
	Statement    string          `json:"statement"`
	CreatedBy    string          `json:"created_by"`
	CreatedAt    chronotime.Time `json:"created_at"`
}
type NewSavedQuery struct {
	WorkspaceID                string
	ConnectionID               *string
	Name, Statement, CreatedBy string
}
type HistoryEntry struct {
	ID           string          `json:"id"`
	ConnectionID string          `json:"connection_id"`
	Statement    string          `json:"statement"`
	OK           bool            `json:"ok"`
	DurationMS   int64           `json:"duration_ms"`
	RowCount     int64           `json:"row_count"`
	Error        *string         `json:"error"`
	UserID       *string         `json:"user_id"`
	CreatedAt    chronotime.Time `json:"created_at"`
	StatementLen *int64          `json:"statement_len,omitempty"`
}
type Dashboard struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	Name        string          `json:"name"`
	Layout      json.RawMessage `json:"layout"`
	RefreshSecs *int64          `json:"refresh_secs"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   chronotime.Time `json:"created_at"`
	UpdatedAt   chronotime.Time `json:"updated_at"`
}

// Double pointers preserve the source tri-state: omitted, explicit null, value.
type DashboardPatch struct {
	Name        *string
	Layout      *json.RawMessage
	RefreshSecs **int64
}
type Widget struct {
	ID           string          `json:"id"`
	WorkspaceID  string          `json:"workspace_id"`
	DashboardID  *string         `json:"dashboard_id"`
	ConnectionID string          `json:"connection_id"`
	Title        string          `json:"title"`
	Statement    string          `json:"statement"`
	Viz          string          `json:"viz"`
	Mapping      json.RawMessage `json:"mapping"`
	Options      json.RawMessage `json:"options"`
	CreatedBy    string          `json:"created_by"`
	CreatedAt    chronotime.Time `json:"created_at"`
	UpdatedAt    chronotime.Time `json:"updated_at"`
}
type NewWidget struct {
	WorkspaceID                         string
	DashboardID                         *string
	ConnectionID, Title, Statement, Viz string
	Mapping, Options                    json.RawMessage
	CreatedBy                           string
}
type WidgetPatch struct {
	DashboardID           **string
	Title, Statement, Viz *string
	Mapping, Options      *json.RawMessage
}
