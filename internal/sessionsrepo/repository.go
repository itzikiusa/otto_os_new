package sessionsrepo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/projectsrepo"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type Repo struct {
	store      *state.Store
	validators Validators
}

func New(store *state.Store, validators ...Validators) *Repo {
	r := &Repo{store: store, validators: Validators{ProjectContext: projectsrepo.New(store).Context}}
	if len(validators) > 0 {
		r.validators = validators[0]
	}
	return r
}
func (r *Repo) Pool() *state.Store { return r.store }
func (r *Repo) Workspace(ctx context.Context, id string) (workspaces.Workspace, error) {
	return workspaces.New(r.store).Get(ctx, id)
}

func dbError(context string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: context}
	}
	return core.Error{Kind: core.Internal, Detail: context + ": " + err.Error()}
}
func jsonValue(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage("null"), nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "json: " + err.Error()}
	}
	return compact.Bytes(), nil
}
func objectValue(raw json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	return fields
}
func referenceID(raw json.RawMessage, key, message string) (*string, error) {
	field, ok := objectValue(raw)[key]
	if !ok || bytes.Equal(bytes.TrimSpace(field), []byte("null")) {
		return nil, nil
	}
	var id string
	if err := json.Unmarshal(field, &id); err != nil || strings.TrimSpace(id) == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: message}
	}
	return &id, nil
}
func (r *Repo) ProjectContext(ctx context.Context, workspace string, meta json.RawMessage) (*string, error) {
	id, err := referenceID(meta, "project_id", "project_id must be a nonempty project ID or null")
	if err != nil || id == nil {
		return nil, err
	}
	if r.validators.ProjectContext == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "session project context resolver is not configured"}
	}
	return r.validators.ProjectContext(ctx, workspace, meta)
}

// ValidateNetworkProfile is the validation part of the source selected-profile
// delegate. Returning an actual launch-time profile awaits that feature port.
func (r *Repo) ValidateNetworkProfile(ctx context.Context, workspace string, meta json.RawMessage) error {
	id, err := referenceID(meta, "network_profile_id", "network_profile_id must be a nonempty ID or null")
	if err != nil || id == nil {
		return err
	}
	if r.validators.NetworkProfile == nil {
		return core.Error{Kind: core.Internal, Detail: "session network profile resolver is not configured"}
	}
	return r.validators.NetworkProfile(ctx, workspace, meta)
}

// storageTime mirrors chrono's to_rfc3339: UTC is +00:00 and subsecond
// precision is 0/3/6/9 digits. SQL compares these timestamp TEXT columns.
func storageTime(t chronotime.Time) string { return t.RFC3339() }

const sessionColumns = sessionmodel.SQLColumns

type scanner interface{ Scan(...any) error }

func scanSession(row scanner) (Session, error) { return sessionmodel.ScanRow(row) }

func (r *Repo) write(ctx context.Context, label, query string, args ...any) error {
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, query, args...); return err })
	if err != nil {
		return dbError(label, err)
	}
	return nil
}
func (r *Repo) list(ctx context.Context, label, query string, args ...any) ([]Session, error) {
	rows, err := r.store.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, dbError(label, err)
	}
	defer rows.Close()
	result := make([]Session, 0)
	for rows.Next() {
		session, err := scanSession(rows)
		if err != nil {
			return nil, dbErrorUnlessCore(label, err)
		}
		result = append(result, session)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError(label, err)
	}
	return result, nil
}
func dbErrorUnlessCore(label string, err error) error {
	var typed core.Error
	if errors.As(err, &typed) {
		return err
	}
	return dbError(label, err)
}
func (r *Repo) Create(ctx context.Context, in NewSession) (Session, error) {
	meta, err := jsonValue(in.Meta)
	if err != nil {
		return Session{}, err
	}
	if _, err := r.ProjectContext(ctx, in.WorkspaceID, meta); err != nil {
		return Session{}, err
	}
	if err := r.ValidateNetworkProfile(ctx, in.WorkspaceID, meta); err != nil {
		return Session{}, err
	}
	id, now := core.NewID(), storageTime(chronotime.Now())
	err = r.write(ctx, "create session", "INSERT INTO sessions (id,workspace_id,kind,provider,title,status,cwd,provider_session_id,connection_id,created_by,created_at,last_active_at,meta_json) VALUES(?,?,?,?,?,'running',?,?,?,?,?,?,?)", id, in.WorkspaceID, in.Kind, in.Provider, in.Title, in.CWD, in.ProviderSessionID, in.ConnectionID, in.CreatedBy, now, now, string(meta))
	if err != nil {
		return Session{}, err
	}
	attributionGeneration.Add(1)
	return r.Get(ctx, id)
}
func (r *Repo) Get(ctx context.Context, id string) (Session, error) {
	s, err := scanSession(r.store.Reader.QueryRowContext(ctx, "SELECT "+sessionColumns+" FROM sessions WHERE id=?", id))
	if err != nil {
		return Session{}, dbErrorUnlessCore("session", err)
	}
	return s, nil
}
func (r *Repo) ListByWorkspace(ctx context.Context, workspace string) ([]Session, error) {
	return r.list(ctx, "sessions", "SELECT "+sessionColumns+" FROM sessions WHERE workspace_id=? ORDER BY created_at", workspace)
}
func (r *Repo) ListByWorkspaceForUser(ctx context.Context, workspace, user string) ([]Session, error) {
	return r.list(ctx, "sessions", "SELECT "+sessionColumns+" FROM sessions WHERE workspace_id=? AND created_by=? ORDER BY created_at", workspace, user)
}
func (r *Repo) ListAll(ctx context.Context) ([]Session, error) {
	return r.list(ctx, "all sessions", "SELECT "+sessionColumns+" FROM sessions ORDER BY created_at DESC")
}
func (r *Repo) UpdateStatus(ctx context.Context, id string, status sessionmodel.Status) error {
	return r.write(ctx, "update session status", "UPDATE sessions SET status=?,last_active_at=? WHERE id=?", status, storageTime(chronotime.Now()), id)
}
func (r *Repo) UpdateStatusKeepActivity(ctx context.Context, id string, status sessionmodel.Status) error {
	return r.write(ctx, "update session status", "UPDATE sessions SET status=? WHERE id=?", status, id)
}
func (r *Repo) SetProviderSession(ctx context.Context, id, provider string) error {
	if err := r.write(ctx, "update session", "UPDATE sessions SET provider_session_id=? WHERE id=?", provider, id); err != nil {
		return err
	}
	attributionGeneration.Add(1)
	return nil
}
func (r *Repo) SetTranscriptPath(ctx context.Context, id, path string) error {
	return r.write(ctx, "update session transcript path", "UPDATE sessions SET transcript_path=? WHERE id=?", path, id)
}
func (r *Repo) TranscriptPath(ctx context.Context, id string) (*string, error) {
	var path sql.NullString
	if err := r.store.Reader.QueryRowContext(ctx, "SELECT transcript_path FROM sessions WHERE id=?", id).Scan(&path); err != nil {
		return nil, dbError("session", err)
	}
	if path.Valid {
		return &path.String, nil
	}
	return nil, nil
}
func (r *Repo) SetTitle(ctx context.Context, id, title string) error {
	return r.write(ctx, "update session", "UPDATE sessions SET title=? WHERE id=?", title, id)
}
func (r *Repo) SetMeta(ctx context.Context, id string, meta json.RawMessage) error {
	raw, err := jsonValue(meta)
	if err != nil {
		return err
	}
	return r.write(ctx, "update session meta", "UPDATE sessions SET meta_json=? WHERE id=?", string(raw), id)
}

const metaObject = "CASE WHEN meta_json IS NOT NULL AND json_valid(meta_json) AND json_type(meta_json)='object' THEN meta_json ELSE '{}' END"

func (r *Repo) MergeMeta(ctx context.Context, id string, patch json.RawMessage) error {
	raw, err := jsonValue(patch)
	if err != nil {
		return err
	}
	return r.write(ctx, "merge session meta", "UPDATE sessions SET meta_json=json_patch("+metaObject+",?) WHERE id=?", string(raw), id)
}
func (r *Repo) ReplaceMetaKeys(ctx context.Context, id string, patch json.RawMessage) error {
	raw, err := jsonValue(patch)
	if err != nil {
		return err
	}
	object := objectValue(raw)
	if _, ok := object["agent_transport"]; ok {
		return core.Error{Kind: core.Invalid, Detail: "session transport is immutable; create a new session to choose another transport"}
	}
	if _, ok := object["account_id"]; ok {
		return core.Error{Kind: core.Invalid, Detail: "session account is immutable; create a new session to choose another account"}
	}
	if _, ok := object["account_label"]; ok {
		return core.Error{Kind: core.Invalid, Detail: "session account is immutable; create a new session to choose another account"}
	}
	if _, ok := object["project_id"]; ok {
		session, err := r.Get(ctx, id)
		if err != nil {
			return err
		}
		if _, err := r.ProjectContext(ctx, session.WorkspaceID, raw); err != nil {
			return err
		}
	}
	if _, ok := object["network_profile_id"]; ok {
		session, err := r.Get(ctx, id)
		if err != nil {
			return err
		}
		if err := r.ValidateNetworkProfile(ctx, session.WorkspaceID, raw); err != nil {
			return err
		}
	}
	if object == nil {
		return nil
	}
	nulls := make(map[string]any)
	for key, value := range object {
		trimmed := bytes.TrimSpace(value)
		if len(trimmed) > 0 && trimmed[0] == '{' {
			nulls[key] = nil
		}
	}
	remove, _ := json.Marshal(nulls)
	return r.write(ctx, "replace session meta keys", "UPDATE sessions SET meta_json=json_patch(json_patch("+metaObject+",?),?) WHERE id=?", string(remove), string(raw), id)
}
func (r *Repo) SetArchived(ctx context.Context, id string, archived bool) error {
	return r.write(ctx, "archive session", "UPDATE sessions SET archived=? WHERE id=?", archived, id)
}
func (r *Repo) Touch(ctx context.Context, id string) error {
	return r.write(ctx, "touch session", "UPDATE sessions SET last_active_at=? WHERE id=?", storageTime(chronotime.Now()), id)
}
func (r *Repo) Delete(ctx context.Context, id string) error {
	if err := r.write(ctx, "delete session", "DELETE FROM sessions WHERE id=?", id); err != nil {
		return err
	}
	attributionGeneration.Add(1)
	return nil
}
