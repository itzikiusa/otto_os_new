package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"strings"

	"github.com/mattn/go-sqlite3"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type ResourceAccessRepo struct{ pool *state.Store }

func NewResourceAccessRepo(pool *state.Store) *ResourceAccessRepo { return &ResourceAccessRepo{pool} }
func now() string                                                 { return chronotime.Now().RFC3339() }
func timestamp(s string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(s)
	if e != nil {
		return chronotime.Time{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", s, e)}
	}
	return v, nil
}
func requiredName(name, entity string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", invalid(entity + " name cannot be empty")
	}
	return name, nil
}
func uniqueError(label, message string, e error) error {
	var db sqlite3.Error
	if errors.As(e, &db) && (db.ExtendedCode == sqlite3.ErrConstraintUnique || db.ExtendedCode == sqlite3.ErrConstraintPrimaryKey) {
		return core.Error{Kind: core.Conflict, Detail: message}
	}
	return dbError(label, e)
}
func (r *ResourceAccessRepo) write(ctx context.Context, fn func(*sql.Tx) error) error {
	e := r.pool.WithWrite(ctx, fn)
	if e != nil {
		var typed core.Error
		if errors.As(e, &typed) {
			return e
		}
		return internal("resource access transaction", e)
	}
	return nil
}
func audit(ctx context.Context, tx *sql.Tx, actor AccessActor, action, target string, detail map[string]any) error {
	detail["effective_user_id"] = actor.EffectiveUserID
	b, e := json.Marshal(detail)
	if e != nil {
		return internal("encode resource access audit", e)
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO audit_log(id,ts,user_id,action,target,detail,ip)VALUES(?,?,?,?,?,?,NULL)`, core.NewID(), now(), actor.RealUserID, action, target, string(b))
	if e != nil {
		return dbError("insert resource access audit", e)
	}
	return nil
}

type scanner interface{ Scan(...any) error }

func scanGroup(row scanner) (AccessGroup, error) {
	var a AccessGroup
	var created, updated string
	if e := row.Scan(&a.ID, &a.Name, &a.Description, &created, &updated); e != nil {
		return a, dbError("access group", e)
	}
	var e error
	a.CreatedAt, e = timestamp(created)
	if e != nil {
		return AccessGroup{}, e
	}
	a.UpdatedAt, e = timestamp(updated)
	return a, e
}

const groupColumns = "id,name,description,created_at,updated_at"

func (r *ResourceAccessRepo) CreateGroup(ctx context.Context, name string, description *string, actor AccessActor) (AccessGroup, error) {
	name, e := requiredName(name, "group")
	if e != nil {
		return AccessGroup{}, e
	}
	id := core.NewID()
	stamp := now()
	e = r.write(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO access_groups(id,name,description,created_at,updated_at)VALUES(?,?,?,?,?)`, id, name, description, stamp, stamp)
		if e != nil {
			return uniqueError("create access group", "access group name already exists", e)
		}
		return audit(ctx, tx, actor, "resource_access.group_create", id, map[string]any{"name": name})
	})
	if e != nil {
		return AccessGroup{}, e
	}
	return r.GetGroup(ctx, id)
}
func (r *ResourceAccessRepo) GetGroup(ctx context.Context, id string) (AccessGroup, error) {
	return scanGroup(r.pool.Reader.QueryRowContext(ctx, "SELECT "+groupColumns+" FROM access_groups WHERE id=?", id))
}
func (r *ResourceAccessRepo) ListGroups(ctx context.Context) ([]AccessGroup, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT "+groupColumns+" FROM access_groups ORDER BY name,id")
	if e != nil {
		return nil, dbError("list access groups", e)
	}
	defer rows.Close()
	out := []AccessGroup{}
	for rows.Next() {
		v, e := scanGroup(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list access groups", e)
	}
	return out, nil
}
func (r *ResourceAccessRepo) UpdateGroup(ctx context.Context, id, name string, description *string, actor AccessActor) (AccessGroup, error) {
	name, e := requiredName(name, "group")
	if e != nil {
		return AccessGroup{}, e
	}
	e = r.write(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE access_groups SET name=?,description=?,updated_at=? WHERE id=?`, name, description, now(), id)
		if e != nil {
			return uniqueError("update access group", "access group name already exists", e)
		}
		n, e := res.RowsAffected()
		if e != nil {
			return dbError("update access group", e)
		}
		if n == 0 {
			return core.Error{Kind: core.NotFound, Detail: "access group"}
		}
		return audit(ctx, tx, actor, "resource_access.group_update", id, map[string]any{"name": name})
	})
	if e != nil {
		return AccessGroup{}, e
	}
	return r.GetGroup(ctx, id)
}
func (r *ResourceAccessRepo) DeleteGroup(ctx context.Context, id string, actor AccessActor) error {
	return r.delete(ctx, "access_groups", id, "access group", "resource_access.group_delete", actor)
}
func (r *ResourceAccessRepo) delete(ctx context.Context, table, id, label, action string, actor AccessActor) error {
	return r.write(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE id=?", id)
		if e != nil {
			return dbError("delete "+label, e)
		}
		n, e := res.RowsAffected()
		if e != nil {
			return dbError("delete "+label, e)
		}
		if n == 0 {
			return core.Error{Kind: core.NotFound, Detail: label}
		}
		return audit(ctx, tx, actor, action, id, map[string]any{})
	})
}
func ensureReference(ctx context.Context, tx *sql.Tx, table, id, label string) error {
	var exists bool
	if e := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+table+" WHERE id=?)", id).Scan(&exists); e != nil {
		return dbError("validate access reference", e)
	}
	if !exists {
		return invalid(fmt.Sprintf("%s '%s' does not exist", label, id))
	}
	return nil
}
func (r *ResourceAccessRepo) AddGroupMember(ctx context.Context, group, user string, actor AccessActor) error {
	return r.setMember(ctx, group, user, true, actor)
}
func (r *ResourceAccessRepo) RemoveGroupMember(ctx context.Context, group, user string, actor AccessActor) error {
	return r.setMember(ctx, group, user, false, actor)
}
func (r *ResourceAccessRepo) setMember(ctx context.Context, group, user string, present bool, actor AccessActor) error {
	return r.write(ctx, func(tx *sql.Tx) error {
		if e := ensureReference(ctx, tx, "access_groups", group, "access group"); e != nil {
			return e
		}
		if e := ensureReference(ctx, tx, "users", user, "user"); e != nil {
			return e
		}
		var res sql.Result
		var e error
		action := "resource_access.member_remove"
		if present {
			res, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO access_group_members(group_id,user_id,created_at)VALUES(?,?,?)`, group, user, now())
			action = "resource_access.member_add"
		} else {
			res, e = tx.ExecContext(ctx, `DELETE FROM access_group_members WHERE group_id=? AND user_id=?`, group, user)
		}
		if e != nil {
			return dbError("change access group member", e)
		}
		n, e := res.RowsAffected()
		if e != nil {
			return dbError("change access group member", e)
		}
		if n > 0 {
			return audit(ctx, tx, actor, action, group, map[string]any{"user_id": user})
		}
		return nil
	})
}
func (r *ResourceAccessRepo) GroupMembers(ctx context.Context, group string) ([]string, error) {
	var exists bool
	if e := r.pool.Reader.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM access_groups WHERE id=?)", group).Scan(&exists); e != nil {
		return nil, dbError("validate access reference", e)
	}
	if !exists {
		return nil, core.Error{Kind: core.NotFound, Detail: "access group"}
	}
	return r.ids(ctx, `SELECT user_id FROM access_group_members WHERE group_id=? ORDER BY user_id`, group, "list access group members")
}
func (r *ResourceAccessRepo) GroupsForUser(ctx context.Context, user string) ([]string, error) {
	return r.ids(ctx, `SELECT group_id FROM access_group_members WHERE user_id=? ORDER BY group_id`, user, "list user access groups")
}
func (r *ResourceAccessRepo) ids(ctx context.Context, q, arg, label string) ([]string, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, q, arg)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, id)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError(label, e)
	}
	return out, nil
}
func validateRole(name string, kind ResourceKind, operations, grantable []string) error {
	if _, e := requiredName(name, "role"); e != nil {
		return e
	}
	if len(operations) == 0 {
		return invalid("role must select at least one operation")
	}
	for _, ops := range [][]string{operations, grantable} {
		for _, op := range ops {
			if e := ValidateOperation(kind, op); e != nil {
				return e
			}
		}
	}
	for _, op := range grantable {
		if !contains(operations, op) {
			return invalid("role grants delegation beyond its allowed operations")
		}
	}
	return nil
}
func encodeStrings(values []string) string {
	b, _ := json.Marshal(stringsOrEmpty(values))
	return string(b)
}
func parseStrings(value, label string) ([]string, error) {
	// The source parses Vec<String>, not tolerant replacement-decoded JSON.
	// Validate the complete JSON value before its scalar string conversion.
	if _, e := serdejson.ParseValue([]byte(value)); e != nil {
		return nil, internal("decode "+label, e)
	}
	var values []string
	var raws []json.RawMessage
	if e := json.Unmarshal([]byte(value), &raws); e != nil || raws == nil {
		if e == nil {
			e = fmt.Errorf("expected array")
		}
		return nil, internal("decode "+label, e)
	}
	values = make([]string, len(raws))
	for i, raw := range raws {
		if len(raw) == 0 || raw[0] != '"' {
			return nil, internal("decode "+label, fmt.Errorf("expected string"))
		}
		if e := json.Unmarshal(raw, &values[i]); e != nil {
			return nil, internal("decode "+label, e)
		}
	}
	return values, nil
}
func scanRole(row scanner) (AccessRole, error) {
	var role AccessRole
	var kind, ops, grantable, created, updated string
	if e := row.Scan(&role.ID, &role.Name, &role.Description, &kind, &ops, &grantable, &created, &updated); e != nil {
		return role, dbError("access role", e)
	}
	var ok bool
	role.Kind, ok = ParseResourceKind(kind)
	if !ok {
		return AccessRole{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("invalid resource kind '%s'", kind)}
	}
	var e error
	if role.Operations, e = parseStrings(ops, "role operations"); e != nil {
		return AccessRole{}, e
	}
	if role.GrantableOperations, e = parseStrings(grantable, "role grantable operations"); e != nil {
		return AccessRole{}, e
	}
	if role.CreatedAt, e = timestamp(created); e != nil {
		return AccessRole{}, e
	}
	role.UpdatedAt, e = timestamp(updated)
	return role, e
}

const roleColumns = "id,name,description,resource_kind,operations_json,grantable_operations_json,created_at,updated_at"

func (r *ResourceAccessRepo) CreateRole(ctx context.Context, name string, description *string, kind ResourceKind, operations, grantable []string, actor AccessActor) (AccessRole, error) {
	if e := validateRole(name, kind, operations, grantable); e != nil {
		return AccessRole{}, e
	}
	id := core.NewID()
	stamp := now()
	name = strings.TrimSpace(name)
	e := r.write(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO access_roles(id,name,description,resource_kind,operations_json,grantable_operations_json,created_at,updated_at)VALUES(?,?,?,?,?,?,?,?)`, id, name, description, string(kind), encodeStrings(operations), encodeStrings(grantable), stamp, stamp)
		if e != nil {
			return uniqueError("create access role", "access role name already exists", e)
		}
		return audit(ctx, tx, actor, "resource_access.role_create", id, map[string]any{"name": name, "resource_kind": kind})
	})
	if e != nil {
		return AccessRole{}, e
	}
	return r.GetRole(ctx, id)
}
func (r *ResourceAccessRepo) GetRole(ctx context.Context, id string) (AccessRole, error) {
	return scanRole(r.pool.Reader.QueryRowContext(ctx, "SELECT "+roleColumns+" FROM access_roles WHERE id=?", id))
}
func (r *ResourceAccessRepo) ListRoles(ctx context.Context) ([]AccessRole, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT "+roleColumns+" FROM access_roles ORDER BY resource_kind,name,id")
	if e != nil {
		return nil, dbError("list access roles", e)
	}
	defer rows.Close()
	out := []AccessRole{}
	for rows.Next() {
		role, e := scanRole(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, role)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list access roles", e)
	}
	return out, nil
}
func (r *ResourceAccessRepo) UpdateRole(ctx context.Context, id, name string, description *string, kind ResourceKind, operations, grantable []string, actor AccessActor) (AccessRole, error) {
	if e := validateRole(name, kind, operations, grantable); e != nil {
		return AccessRole{}, e
	}
	name = strings.TrimSpace(name)
	e := r.write(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE access_roles SET name=?,description=?,resource_kind=?,operations_json=?,grantable_operations_json=?,updated_at=? WHERE id=?`, name, description, string(kind), encodeStrings(operations), encodeStrings(grantable), now(), id)
		if e != nil {
			return uniqueError("update access role", "access role name already exists", e)
		}
		n, e := res.RowsAffected()
		if e != nil {
			return dbError("update access role", e)
		}
		if n == 0 {
			return core.Error{Kind: core.NotFound, Detail: "access role"}
		}
		return audit(ctx, tx, actor, "resource_access.role_update", id, map[string]any{"name": name, "resource_kind": kind})
	})
	if e != nil {
		return AccessRole{}, e
	}
	return r.GetRole(ctx, id)
}
func (r *ResourceAccessRepo) DeleteRole(ctx context.Context, id string, actor AccessActor) error {
	return r.delete(ctx, "access_roles", id, "access role", "resource_access.role_delete", actor)
}
