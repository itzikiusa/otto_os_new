package mcprepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/state"
)

const FullProfileID = "full"
const duplicateProfileName = "an MCP profile with this name already exists"

type Profiles struct{ store *state.Store }

func NewProfiles(store *state.Store) *Profiles { return &Profiles{store: store} }

const profileColumns = `id,name,description,all_tools,groups_json,include_tools_json,exclude_tools_json,builtin,locked,is_default,created_by,created_at,updated_at`

func readProfile(row scanner) (mcp.ProfileRow, error) {
	var v mcp.ProfileRow
	var all, builtin, locked, def int64
	var groups, inc, exc string
	err := row.Scan(&v.ID, &v.Name, &v.Description, &all, &groups, &inc, &exc, &builtin, &locked, &def, &v.CreatedBy, &v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return v, err
	}
	v.AllTools = all != 0
	v.Groups = parseVector(groups)
	v.IncludeTools = parseVector(inc)
	v.ExcludeTools = parseVector(exc)
	v.Builtin = builtin != 0
	v.Locked = locked != 0
	v.IsDefault = def != 0
	return v, nil
}
func (r *Profiles) List(ctx context.Context) ([]mcp.ProfileRow, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT `+profileColumns+` FROM mcp_profiles ORDER BY locked DESC,builtin DESC,name COLLATE NOCASE,id`)
	if err != nil {
		return nil, dbError("mcp profiles", err)
	}
	defer rows.Close()
	out := []mcp.ProfileRow{}
	for rows.Next() {
		v, err := readProfile(rows)
		if err != nil {
			return nil, dbError("mcp profiles", err)
		}
		out = append(out, v)
	}
	return out, dbError("mcp profiles", rows.Err())
}
func (r *Profiles) Get(ctx context.Context, id string) (mcp.ProfileRow, error) {
	v, err := readProfile(r.store.Reader.QueryRowContext(ctx, `SELECT `+profileColumns+` FROM mcp_profiles WHERE id=?`, id))
	return v, dbError("mcp profile", err)
}
func (r *Profiles) Default(ctx context.Context) (mcp.ProfileRow, error) {
	v, err := readProfile(r.store.Reader.QueryRowContext(ctx, `SELECT `+profileColumns+` FROM mcp_profiles WHERE is_default=1 OR id=? ORDER BY is_default DESC LIMIT 1`, FullProfileID))
	return v, dbError("default mcp profile", err)
}
func (r *Profiles) Resolve(ctx context.Context, ids []string) ([]mcp.ProfileRow, error) {
	return r.resolve(ctx, ids, false)
}

// ResolveStrict requires every explicit profile to exist before a call can run.
func (r *Profiles) ResolveStrict(ctx context.Context, ids []string) ([]mcp.ProfileRow, error) {
	if len(ids) == 0 {
		return nil, core.Error{Kind: core.Invalid, Detail: "empty MCP profile parameter"}
	}
	return r.resolve(ctx, ids, true)
}

func (r *Profiles) resolve(ctx context.Context, ids []string, strict bool) ([]mcp.ProfileRow, error) {
	out := []mcp.ProfileRow{}
	seen := map[string]bool{}
	for _, id := range ids {
		var v mcp.ProfileRow
		var err error
		if id == "default" {
			v, err = r.Default(ctx)
		} else {
			v, err = r.Get(ctx, id)
		}
		if err != nil {
			var domain core.Error
			if !strict && id != "default" && errors.As(err, &domain) && domain.Kind == core.NotFound {
				continue
			}
			return nil, err
		}
		if !seen[v.ID] {
			seen[v.ID] = true
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		value, err := r.Default(ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, nil
}
func (r *Profiles) Create(ctx context.Context, f mcp.ProfileFields, createdBy *string) (mcp.ProfileRow, error) {
	id, stamp := core.NewID(), now()
	_, err := r.store.Writer.ExecContext(ctx, `INSERT INTO mcp_profiles(id,name,description,all_tools,groups_json,include_tools_json,exclude_tools_json,builtin,locked,is_default,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,0,0,0,?,?,?)`, id, f.Name, f.Description, f.AllTools, vector(f.Groups), vector(f.IncludeTools), vector(f.ExcludeTools), createdBy, stamp, stamp)
	if err != nil {
		return mcp.ProfileRow{}, uniqueError("create mcp profile", duplicateProfileName, err)
	}
	return r.Get(ctx, id)
}
func (r *Profiles) Update(ctx context.Context, id string, f mcp.ProfileFields) (mcp.ProfileRow, error) {
	cur, err := r.Get(ctx, id)
	if err != nil {
		return cur, err
	}
	if cur.Locked {
		return mcp.ProfileRow{}, core.Error{Kind: core.Invalid, Detail: "the " + cur.Name + " profile is built in and can't be edited — duplicate it instead"}
	}
	_, err = r.store.Writer.ExecContext(ctx, `UPDATE mcp_profiles SET name=?,description=?,all_tools=?,groups_json=?,include_tools_json=?,exclude_tools_json=?,updated_at=? WHERE id=?`, f.Name, f.Description, f.AllTools, vector(f.Groups), vector(f.IncludeTools), vector(f.ExcludeTools), now(), id)
	if err != nil {
		return mcp.ProfileRow{}, uniqueError("update mcp profile", duplicateProfileName, err)
	}
	return r.Get(ctx, id)
}
func (r *Profiles) Delete(ctx context.Context, id string) (mcp.ProfileRow, error) {
	cur, err := r.Get(ctx, id)
	if err != nil {
		return cur, err
	}
	if cur.Locked {
		return mcp.ProfileRow{}, core.Error{Kind: core.Invalid, Detail: "the " + cur.Name + " profile is built in and can't be deleted"}
	}
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM mcp_profiles WHERE id=?`, id); err != nil {
			return dbError("delete mcp profile", err)
		}
		if cur.IsDefault {
			if _, err := tx.ExecContext(ctx, `UPDATE mcp_profiles SET is_default=1 WHERE id=?`, FullProfileID); err != nil {
				return dbError("restore default mcp profile", err)
			}
		}
		return nil
	})
	if err != nil {
		return mcp.ProfileRow{}, dbError("delete mcp profile", err)
	}
	return cur, nil
}

// SwitchProfileDefault is shared with state-archive restore on its transaction.
func SwitchProfileDefault(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE mcp_profiles SET is_default=0 WHERE is_default=1`); err != nil {
		return dbError("set default mcp profile", err)
	}
	_, err := tx.ExecContext(ctx, `UPDATE mcp_profiles SET is_default=1,updated_at=? WHERE id=?`, now(), id)
	return dbError("set default mcp profile", err)
}
func (r *Profiles) SetDefault(ctx context.Context, id string) (mcp.ProfileRow, error) {
	if _, err := r.Get(ctx, id); err != nil {
		return mcp.ProfileRow{}, err
	}
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error { return SwitchProfileDefault(ctx, tx, id) })
	if err != nil {
		return mcp.ProfileRow{}, dbError("set default mcp profile", err)
	}
	return r.Get(ctx, id)
}
