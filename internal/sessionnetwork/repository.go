package sessionnetwork

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/state"
)

type Repo struct{ store *state.Store }

func NewRepo(store *state.Store) *Repo { return &Repo{store} }
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}

type scanner interface{ Scan(...any) error }

func scanProfile(row scanner, label string) (Profile, error) {
	var p Profile
	var endpoints, created, updated string
	var archived int64
	e := row.Scan(&p.ID, &p.WorkspaceID, &p.Name, &p.SSHConnectionID, &endpoints, &archived, &p.Version, &p.CreatedBy, &created, &updated)
	if e != nil {
		return p, dbError(label, e)
	}
	p.Archived = archived != 0
	p.Endpoints, e = decodeEndpoints([]byte(endpoints))
	if e != nil {
		return p, core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	p.CreatedAt, e = parseTimestamp(created)
	if e != nil {
		return p, e
	}
	p.UpdatedAt, e = parseTimestamp(updated)
	return p, e
}

const profileColumns = "id,workspace_id,name,ssh_connection_id,endpoints_json,archived,version,created_by,created_at,updated_at"

func (r *Repo) Get(ctx context.Context, id string) (Profile, error) {
	return scanProfile(r.store.Reader.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM network_profiles WHERE id=?", id), "network profile")
}
func (r *Repo) List(ctx context.Context, workspace string) ([]Profile, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+profileColumns+" FROM network_profiles WHERE workspace_id=? ORDER BY name,id", workspace)
	if e != nil {
		return nil, dbError("list network profiles", e)
	}
	defer rows.Close()
	out := []Profile{}
	for rows.Next() {
		p, e := scanProfile(rows, "list network profiles")
		if e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, dbError("list network profiles", rows.Err())
}
func (r *Repo) validateConnection(ctx context.Context, workspace string, input ProfileInput) error {
	if e := input.Validate(); e != nil {
		return e
	}
	c, e := connectionsrepo.New(r.store).Get(ctx, input.SSHConnectionID)
	if e != nil {
		return e
	}
	if c.Kind != connectionsrepo.SSH {
		return invalid("network profiles require an SSH connection")
	}
	if c.WorkspaceID != nil && *c.WorkspaceID != workspace {
		return core.Error{Kind: core.Forbidden, Detail: "SSH connection belongs to another workspace"}
	}
	return nil
}
func (r *Repo) Create(ctx context.Context, workspace, user string, input ProfileInput) (Profile, error) {
	if e := r.validateConnection(ctx, workspace, input); e != nil {
		return Profile{}, e
	}
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	raw, _ := json.Marshal(input.Endpoints)
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "INSERT INTO network_profiles(id,workspace_id,name,ssh_connection_id,endpoints_json,archived,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)", id, workspace, strings.TrimSpace(input.Name), input.SSHConnectionID, string(raw), input.Archived, user, now, now)
		return dbError("create network profile", e)
	})
	if e != nil {
		return Profile{}, e
	}
	return r.Get(ctx, id)
}
func (r *Repo) Update(ctx context.Context, id string, input ProfileInput, version int64) (Profile, error) {
	previous, e := r.Get(ctx, id)
	if e != nil {
		return Profile{}, e
	}
	if e = r.validateConnection(ctx, previous.WorkspaceID, input); e != nil {
		return Profile{}, e
	}
	raw, _ := json.Marshal(input.Endpoints)
	e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		changed, e := tx.ExecContext(ctx, "UPDATE network_profiles SET name=?,ssh_connection_id=?,endpoints_json=?,archived=?,version=version+1,updated_at=? WHERE id=? AND version=?", strings.TrimSpace(input.Name), input.SSHConnectionID, string(raw), input.Archived, chronotime.Now().RFC3339(), id, version)
		if e != nil {
			return dbError("update network profile", e)
		}
		n, e := changed.RowsAffected()
		if e != nil {
			return dbError("update network profile", e)
		}
		if n == 0 {
			return core.Error{Kind: core.Conflict, Detail: "network profile changed; reload before saving"}
		}
		return nil
	})
	if e != nil {
		return Profile{}, e
	}
	return r.Get(ctx, id)
}
func (r *Repo) Selected(ctx context.Context, workspace string, meta json.RawMessage) (*Profile, error) {
	m, e := valueObject(meta)
	if e != nil {
		return nil, invalid(e.Error())
	}
	raw := m["network_profile_id"]
	if rawNull(raw) {
		return nil, nil
	}
	var id string
	if json.Unmarshal(raw, &id) != nil || strings.TrimSpace(id) == "" {
		return nil, invalid("network_profile_id must be a nonempty ID or null")
	}
	p, e := r.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	if p.WorkspaceID != workspace {
		return nil, core.Error{Kind: core.Forbidden, Detail: "network profile belongs to another workspace"}
	}
	if p.Archived {
		return nil, invalid("network profile is archived; select another profile")
	}
	if e = p.Validate(); e != nil {
		return nil, e
	}
	return &p, nil
}
