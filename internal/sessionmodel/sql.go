package sessionmodel

import (
	"database/sql"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

// Canonical SQL projection/decoder shared by SessionsRepo and common Projects.
// Metadata is a freshly materialized source Value, not a raw JSON column.
const SQLColumns = "id,workspace_id,kind,provider,title,status,cwd,provider_session_id,connection_id,created_by,created_at,last_active_at,archived,meta_json"

func Columns() string { return SQLColumns }

func ScanRow(row interface{ Scan(...any) error }) (Session, error) {
	var s Session
	var kind, status, created, active, meta string
	var provider, connection sql.NullString
	var archived int64
	if err := row.Scan(&s.ID, &s.WorkspaceID, &kind, &s.Provider, &s.Title, &status, &s.CWD, &provider, &connection, &s.CreatedBy, &created, &active, &archived, &meta); err != nil {
		return Session{}, err
	}
	var ok bool
	if s.Kind, ok = ParseKind(kind); !ok {
		return Session{}, core.Error{Kind: core.Internal, Detail: "bad session kind"}
	}
	if s.Status, ok = ParseStatus(status); !ok {
		return Session{}, core.Error{Kind: core.Internal, Detail: "bad session status"}
	}
	var err error
	if s.CreatedAt, err = chronotime.ParseRFC3339Detailed(created); err != nil {
		return Session{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", created, err)}
	}
	if s.LastActiveAt, err = chronotime.ParseRFC3339Detailed(active); err != nil {
		return Session{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", active, err)}
	}
	s.Archived = archived != 0
	value, err := orderedjson.Decode([]byte(meta))
	if err != nil {
		detail := err.Error()
		if diagnostic, ok := err.(*serdejson.Error); ok {
			detail = diagnostic.Plain()
		}
		return Session{}, core.Error{Kind: core.Internal, Detail: "bad json column: " + detail}
	}
	s.Meta, err = orderedjson.Marshal(value)
	if err != nil {
		return Session{}, core.Error{Kind: core.Internal, Detail: "bad json column: " + err.Error()}
	}
	if provider.Valid {
		s.ProviderSessionID = &provider.String
	}
	if connection.Valid {
		s.ConnectionID = &connection.String
	}
	return s, nil
}
