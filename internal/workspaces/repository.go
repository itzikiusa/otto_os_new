package workspaces

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mattn/go-sqlite3"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type Repo struct{ store *state.Store }

func New(store *state.Store) *Repo { return &Repo{store: store} }

func (r *Repo) Create(ctx context.Context, name, rootPath, creator string) (Workspace, error) {
	id := core.NewID()
	_, err := r.write(ctx, "create workspace",
		`INSERT INTO workspaces (id, name, root_path, settings_json, archived, created_at)
		 VALUES (?, ?, ?, '{}', 0, ?)`, id, name, rootPath, timestampNow())
	if err != nil {
		return Workspace{}, err
	}
	// Source performs these as separate commits: membership failure does not
	// roll back the workspace INSERT. Keep that observable repository behavior.
	if err := r.SetMember(ctx, id, creator, Admin); err != nil {
		return Workspace{}, err
	}
	return r.Get(ctx, id)
}

const columns = "id, name, root_path, settings_json, archived, created_at"

func (r *Repo) Get(ctx context.Context, id string) (Workspace, error) {
	w, _, err := scanWorkspace(r.store.Reader.QueryRowContext(ctx, "SELECT "+columns+" FROM workspaces WHERE id = ?", id), "workspace", false)
	return w, err
}

// EditSettings runs the synchronous edit under BEGIN IMMEDIATE against the
// latest stored value. Go methods cannot have independent type parameters, so
// the callback's arbitrary result is returned as any instead of Rust's T.
func (r *Repo) EditSettings(ctx context.Context, id string, edit func(*any) any) (any, error) {
	return r.editSettings(ctx, id, edit, decodeJSON, encodeJSON)
}
func (r *Repo) editSettings(ctx context.Context, id string, edit func(*any) any, decode func(string) (any, error), encode func(any) (string, error)) (any, error) {
	var result any
	callbackSucceeded := false
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRowContext(ctx, "SELECT settings_json FROM workspaces WHERE id = ?", id).Scan(&raw); err != nil {
			return dbError("workspace settings", err)
		}
		settings, err := decode(raw)
		if err != nil {
			return err
		}
		result = edit(&settings)
		encoded, err := encode(settings)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE workspaces SET settings_json = ? WHERE id = ?", encoded, id); err != nil {
			return dbError("save workspace settings", err)
		}
		callbackSucceeded = true
		return nil
	})
	if err != nil {
		var domain core.Error
		if errors.As(err, &domain) {
			return nil, err
		}
		operation := "edit workspace settings"
		if callbackSucceeded {
			operation = "commit workspace settings"
		}
		return nil, dbError(operation, err)
	}
	return result, nil
}

func (r *Repo) EnsureScratch(ctx context.Context, home string) (Workspace, error) {
	_, err := r.write(ctx, "ensure scratch workspace",
		`INSERT OR IGNORE INTO workspaces (id, name, root_path, settings_json, archived, created_at)
		 VALUES (?, 'Scratch', ?, '{}', 0, ?)`, ScratchWorkspaceID, home, timestampNow())
	if err != nil {
		return Workspace{}, err
	}
	_, err = r.write(ctx, "ensure scratch workspace", "UPDATE workspaces SET name = 'Scratch', root_path = ?, archived = 0 WHERE id = ?", home, ScratchWorkspaceID)
	if err != nil {
		return Workspace{}, err
	}
	return r.Get(ctx, ScratchWorkspaceID)
}

func (r *Repo) ListAll(ctx context.Context) ([]Workspace, error) {
	return r.list(ctx, "SELECT "+columns+" FROM workspaces ORDER BY archived, created_at")
}

func (r *Repo) ListUserAll(ctx context.Context) ([]Workspace, error) {
	return r.list(ctx, "SELECT "+columns+" FROM workspaces WHERE id <> ? ORDER BY archived, created_at", ScratchWorkspaceID)
}

func (r *Repo) ListForUser(ctx context.Context, userID string) ([]WorkspaceWithRole, error) {
	return r.listForUser(ctx, userID, false)
}

func (r *Repo) ListUserForUser(ctx context.Context, userID string) ([]WorkspaceWithRole, error) {
	return r.listForUser(ctx, userID, true)
}

func (r *Repo) Update(ctx context.Context, id string, name, rootPath *string, settings *any, archived *bool) (Workspace, error) {
	var encoded any
	if settings != nil {
		raw, err := encodeJSON(*settings)
		if err != nil {
			return Workspace{}, err
		}
		encoded = raw
	}
	_, err := r.write(ctx, "update workspace",
		`UPDATE workspaces SET name = COALESCE(?, name), root_path = COALESCE(?, root_path),
		 settings_json = CASE WHEN ? IS NULL THEN settings_json
		 WHEN json_type(settings_json, '$.context') IS NULL THEN json_remove(?, '$.context')
		 ELSE json_set(?, '$.context', json_extract(settings_json, '$.context')) END,
		 archived = COALESCE(?, archived) WHERE id = ?`, name, rootPath, encoded, encoded, encoded, archived, id)
	if err != nil {
		return Workspace{}, err
	}
	return r.Get(ctx, id)
}

func (r *Repo) PatchSettings(ctx context.Context, id string, patch any) (Workspace, error) {
	if err := ValidateSettingsPatch(patch); err != nil {
		return Workspace{}, err
	}
	encoded, err := encodeJSON(patch)
	if err != nil {
		return Workspace{}, err
	}
	changed, err := r.write(ctx, "patch workspace settings", "UPDATE workspaces SET settings_json = json_patch(settings_json, ?) WHERE id = ?", encoded, id)
	if err != nil {
		return Workspace{}, err
	}
	if changed == 0 {
		return Workspace{}, core.Error{Kind: core.NotFound, Detail: "workspace"}
	}
	return r.Get(ctx, id)
}

func ValidateSettingsPatch(patch any) error {
	raw, err := json.Marshal(patch)
	if err != nil {
		return core.Error{Kind: core.Invalid, Detail: "settings_patch must be an object"}
	}
	value, err := decodeJSON(string(raw))
	if err != nil {
		return err
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return core.Error{Kind: core.Invalid, Detail: "settings_patch must be an object"}
	}
	if _, exists := fields["context"]; exists {
		return core.Error{Kind: core.Invalid, Detail: "context must be updated through the workspace context API"}
	}
	return nil
}

func (r *Repo) UpdateRepoRules(ctx context.Context, id, rules string) error {
	changed, err := r.write(ctx, "update workspace repo rules", "UPDATE workspaces SET settings_json = json_set(settings_json, '$.context.repo_rules_md', ?) WHERE id = ?", rules, id)
	if err != nil {
		return err
	}
	if changed == 0 {
		return core.Error{Kind: core.NotFound, Detail: "workspace"}
	}
	return nil
}

func (r *Repo) ReplaceMembers(ctx context.Context, workspaceID string, members []SetMemberEntry) error {
	seen := make(map[string]struct{}, len(members))
	for _, member := range members {
		if _, duplicate := seen[member.UserID]; duplicate {
			return core.Error{Kind: core.Invalid, Detail: "duplicate workspace member"}
		}
		seen[member.UserID] = struct{}{}
	}
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM workspace_members WHERE workspace_id = ?", workspaceID); err != nil {
			return dbError("replace members", err)
		}
		for _, member := range members {
			_, err := tx.ExecContext(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES (?, ?, ?)", workspaceID, member.UserID, member.Role.String())
			if err != nil {
				var sqliteError sqlite3.Error
				if errors.As(err, &sqliteError) && sqliteError.ExtendedCode == sqlite3.ErrConstraintForeignKey {
					return core.Error{Kind: core.Invalid, Detail: "workspace member does not exist"}
				}
				return dbError("replace members", err)
			}
		}
		return nil
	})
	if err != nil {
		var domain core.Error
		if errors.As(err, &domain) {
			return err
		}
		return dbError("replace members", err)
	}
	return nil
}

func (r *Repo) SetMember(ctx context.Context, workspaceID, userID string, role Role) error {
	_, err := r.write(ctx, "set member",
		`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES (?, ?, ?)
		 ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = excluded.role`, workspaceID, userID, role.String())
	return err
}

func (r *Repo) RemoveMember(ctx context.Context, workspaceID, userID string) error {
	_, err := r.write(ctx, "remove member", "DELETE FROM workspace_members WHERE workspace_id = ? AND user_id = ?", workspaceID, userID)
	return err
}

func (r *Repo) Members(ctx context.Context, workspaceID string) ([]Member, error) {
	rows, err := r.store.Reader.QueryContext(ctx,
		`SELECT m.user_id, m.role, u.username, u.display_name FROM workspace_members m
		 JOIN users u ON u.id = m.user_id WHERE m.workspace_id = ? ORDER BY u.username`, workspaceID)
	if err != nil {
		return nil, dbError("members", err)
	}
	defer rows.Close()
	members := make([]Member, 0)
	for rows.Next() {
		var member Member
		var rawRole string
		if err := rows.Scan(&member.UserID, &rawRole, &member.Username, &member.DisplayName); err != nil {
			return nil, dbError("members", err)
		}
		role, ok := ParseRole(rawRole)
		if !ok {
			return nil, core.Error{Kind: core.Internal, Detail: "bad role"}
		}
		member.Role = role
		members = append(members, member)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("members", err)
	}
	return members, nil
}

func (r *Repo) RoleOf(ctx context.Context, user identity.User, workspaceID string) (*Role, error) {
	if user.IsRoot {
		role := Admin
		return &role, nil
	}
	if workspaceID == ScratchWorkspaceID {
		role := Editor
		return &role, nil
	}
	var raw string
	err := r.store.Reader.QueryRowContext(ctx, "SELECT role FROM workspace_members WHERE workspace_id = ? AND user_id = ?", workspaceID, user.ID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError("role", err)
	}
	role, ok := ParseRole(raw)
	if !ok {
		return nil, nil
	}
	return &role, nil
}

func (r *Repo) list(ctx context.Context, query string, args ...any) ([]Workspace, error) {
	rows, err := r.store.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, dbError("workspaces", err)
	}
	defer rows.Close()
	workspaces := make([]Workspace, 0)
	for rows.Next() {
		workspace, _, err := scanWorkspace(rows, "workspaces", false)
		if err != nil {
			return nil, err
		}
		workspaces = append(workspaces, workspace)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("workspaces", err)
	}
	return workspaces, nil
}

func (r *Repo) listForUser(ctx context.Context, userID string, hideScratch bool) ([]WorkspaceWithRole, error) {
	query := `SELECT w.id, w.name, w.root_path, w.settings_json, w.archived, w.created_at, m.role AS my_role
	 FROM workspaces w JOIN workspace_members m ON m.workspace_id = w.id WHERE m.user_id = ?`
	args := []any{userID}
	if hideScratch {
		query += " AND w.id <> ?"
		args = append(args, ScratchWorkspaceID)
	}
	query += " ORDER BY w.archived, w.created_at"
	rows, err := r.store.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, dbError("workspaces", err)
	}
	defer rows.Close()
	workspaces := make([]WorkspaceWithRole, 0)
	for rows.Next() {
		workspace, role, err := scanWorkspace(rows, "workspaces", true)
		if err != nil {
			return nil, err
		}
		workspaces = append(workspaces, WorkspaceWithRole{Workspace: workspace, MyRole: *role})
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("workspaces", err)
	}
	return workspaces, nil
}

type scanner interface{ Scan(...any) error }

func scanWorkspace(row scanner, operation string, withRole bool) (Workspace, *Role, error) {
	var workspace Workspace
	var settings, created, rawRole string
	var archived int64
	args := []any{&workspace.ID, &workspace.Name, &workspace.RootPath, &settings, &archived, &created}
	if withRole {
		args = append(args, &rawRole)
	}
	if err := row.Scan(args...); err != nil {
		return Workspace{}, nil, dbError(operation, err)
	}
	var role *Role
	if withRole {
		parsed, ok := ParseRole(rawRole)
		if !ok {
			return Workspace{}, nil, core.Error{Kind: core.Internal, Detail: "bad role"}
		}
		role = &parsed
	}
	var err error
	workspace.Settings, err = decodeJSON(settings)
	if err != nil {
		return Workspace{}, nil, err
	}
	parsed, err := chronotime.ParseRFC3339(created)
	if err != nil {
		return Workspace{}, nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", created, err)}
	}
	workspace.CreatedAt, workspace.Archived = parsed, archived != 0
	return workspace, role, nil
}

func (r *Repo) write(ctx context.Context, operation, query string, args ...any) (int64, error) {
	var affected int64
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		affected, err = result.RowsAffected()
		return err
	})
	if err != nil {
		return 0, dbError(operation, err)
	}
	return affected, nil
}

func dbError(operation string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: operation}
	}
	return core.Error{Kind: core.Internal, Detail: operation + ": " + err.Error()}
}

func decodeJSON(raw string) (any, error) {
	if _, e := serdejson.ParseValue([]byte(raw)); e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
	}
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + err.Error()}
	}
	return value, nil
}

func encodeJSON(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", core.Error{Kind: core.Internal, Detail: "bad json column: " + err.Error()}
	}
	return string(raw), nil
}

func timestampNow() string { return chronotime.Now().RFC3339() }
