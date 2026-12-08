package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"otto/internal/core"
)

func decodePolicy(value, label string) (AccessPolicy, error) {
	var p AccessPolicy
	if e := json.Unmarshal([]byte(value), &p); e != nil {
		return AccessPolicy{}, internal("decode "+label, e)
	}
	return p, nil
}
func (r *ResourceAccessRepo) GetPolicy(ctx context.Context, kind ResourceKind, id string) (AccessPolicy, error) {
	var revision int64
	e := r.pool.Reader.QueryRowContext(ctx, `SELECT revision FROM resource_access_policies WHERE resource_kind=? AND resource_id=?`, string(kind), id).Scan(&revision)
	if errors.Is(e, sql.ErrNoRows) {
		return LegacyPolicy(kind, id), nil
	}
	if e != nil {
		return AccessPolicy{}, dbError("resource access policy", e)
	}
	return r.GetPolicyVersion(ctx, kind, id, revision)
}
func (r *ResourceAccessRepo) GetPolicyVersion(ctx context.Context, kind ResourceKind, id string, revision int64) (AccessPolicy, error) {
	var raw string
	e := r.pool.Reader.QueryRowContext(ctx, `SELECT policy_json FROM resource_access_policy_versions WHERE resource_kind=? AND resource_id=? AND revision=?`, string(kind), id, revision).Scan(&raw)
	if e != nil {
		return AccessPolicy{}, dbError("resource access policy version", e)
	}
	return decodePolicy(raw, "resource access policy")
}
func resourceTable(kind ResourceKind) (string, error) {
	switch kind {
	case Connection:
		return "connections", nil
	case MCPServer:
		return "mcp_servers", nil
	case AWSAccount:
		return "aws_accounts", nil
	case K8sCluster:
		return "k8s_clusters", nil
	}
	return "", invalid("invalid resource kind")
}
func (r *ResourceAccessRepo) GetLivePolicy(ctx context.Context, kind ResourceKind, id string) (AccessPolicy, error) {
	table, e := resourceTable(kind)
	if e != nil {
		return AccessPolicy{}, e
	}
	q := `SELECT EXISTS(SELECT 1 FROM ` + table + ` WHERE id=?1),p.revision,v.policy_json FROM (SELECT 1) AS one LEFT JOIN resource_access_policies p ON p.resource_kind=?2 AND p.resource_id=?1 LEFT JOIN resource_access_policy_versions v ON v.resource_kind=p.resource_kind AND v.resource_id=p.resource_id AND v.revision=p.revision`
	var present bool
	var revision sql.NullInt64
	var raw sql.NullString
	e = r.pool.Reader.QueryRowContext(ctx, q, id, string(kind)).Scan(&present, &revision, &raw)
	if e != nil {
		return AccessPolicy{}, dbError("live resource access policy", e)
	}
	if !present {
		return AccessPolicy{}, core.Error{Kind: core.NotFound, Detail: string(kind) + " resource"}
	}
	if !revision.Valid {
		return LegacyPolicy(kind, id), nil
	}
	if !raw.Valid {
		return AccessPolicy{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("live resource access policy version: revision %d missing", revision.Int64)}
	}
	return decodePolicy(raw.String, "live resource access policy")
}
func (r *ResourceAccessRepo) EnforcedIDs(ctx context.Context, kind ResourceKind) (map[string]bool, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, `SELECT p.resource_id,v.policy_json FROM resource_access_policies p JOIN resource_access_policy_versions v ON v.resource_kind=p.resource_kind AND v.resource_id=p.resource_id AND v.revision=p.revision WHERE p.resource_kind=?`, string(kind))
	if e != nil {
		return nil, dbError("enforced resource policies", e)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id, raw string
		if e = rows.Scan(&id, &raw); e != nil {
			return nil, dbError("enforced resource policies", e)
		}
		p, e := decodePolicy(raw, "resource access policy")
		if e != nil {
			return nil, e
		}
		if p.Mode == Enforced {
			out[id] = true
		}
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("enforced resource policies", e)
	}
	return out, nil
}
func (r *ResourceAccessRepo) PutPolicy(ctx context.Context, policy AccessPolicy, expected int64, actor AccessActor) (AccessPolicy, error) {
	if expected < 0 {
		return AccessPolicy{}, invalid("expected revision cannot be negative")
	}
	if e := ValidatePolicy(policy); e != nil {
		return AccessPolicy{}, e
	}
	stored := policy
	stored.Revision = expected + 1
	e := r.write(ctx, func(tx *sql.Tx) error {
		return writePolicy(ctx, tx, stored, expected, actor)
	})
	if e != nil {
		return AccessPolicy{}, e
	}
	return stored, nil
}

func writePolicy(ctx context.Context, tx *sql.Tx, stored AccessPolicy, expected int64, actor AccessActor) error {
	for _, rule := range stored.Rules {
		table, label := "users", "user"
		if rule.SubjectKind == SubjectGroup {
			table, label = "access_groups", "access group"
		}
		if e := ensureReference(ctx, tx, table, rule.SubjectID, label); e != nil {
			return e
		}
		if rule.CredentialConnectionID != nil {
			if e := ensureReference(ctx, tx, "connections", *rule.CredentialConnectionID, "credential connection"); e != nil {
				return e
			}
		}
	}
	var res sql.Result
	var e error
	stamp := now()
	if expected == 0 {
		res, e = tx.ExecContext(ctx, `INSERT INTO resource_access_policies(resource_kind,resource_id,mode,revision,updated_at)VALUES(?,?,?,1,?)ON CONFLICT(resource_kind,resource_id)DO NOTHING`, string(stored.Kind), stored.ResourceID, string(stored.Mode), stamp)
	} else {
		res, e = tx.ExecContext(ctx, `UPDATE resource_access_policies SET mode=?,revision=?,updated_at=? WHERE resource_kind=? AND resource_id=? AND revision=?`, string(stored.Mode), stored.Revision, stamp, string(stored.Kind), stored.ResourceID, expected)
	}
	if e != nil {
		return dbError("update resource access policy", e)
	}
	n, e := res.RowsAffected()
	if e != nil {
		return dbError("update resource access policy", e)
	}
	if n == 0 {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("resource access policy revision %d is stale", expected)}
	}
	raw, e := json.Marshal(stored)
	if e != nil {
		return internal("encode resource access policy", e)
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO resource_access_policy_versions(resource_kind,resource_id,revision,policy_json,actor_user_id,effective_user_id,created_at)VALUES(?,?,?,?,?,?,?)`, string(stored.Kind), stored.ResourceID, stored.Revision, string(raw), actor.RealUserID, actor.EffectiveUserID, stamp)
	if e != nil {
		return dbError("insert resource access policy version", e)
	}
	return audit(ctx, tx, actor, "resource_access.policy_update", string(stored.Kind)+":"+stored.ResourceID, map[string]any{"previous_revision": expected, "revision": stored.Revision, "mode": stored.Mode, "policy": stored})
}

func (r *ResourceAccessRepo) InitializeOwnerPolicy(ctx context.Context, kind ResourceKind, id, owner string, operations, grantable []string, actor AccessActor) (AccessPolicy, error) {
	current, e := r.GetPolicy(ctx, kind, id)
	if e != nil {
		return AccessPolicy{}, e
	}
	expected := int64(-1)
	if current.Mode == Legacy && current.Revision == 0 && len(current.Rules) == 0 {
		expected = 0
	}
	if current.Mode == Enforced && current.Revision == 1 && len(current.Rules) == 0 {
		expected = 1
	}
	if expected < 0 {
		return AccessPolicy{}, core.Error{Kind: core.Conflict, Detail: "resource access policy is already initialized"}
	}
	p := ownerPolicy(kind, id, owner, Enforced, operations, grantable)
	p.Revision = expected
	return r.PutPolicy(ctx, p, expected, actor)
}

// InitializeNativeMCPOwnerPolicy replaces the empty bootstrap policy while a
// new Direct server's INSERT is still inside the caller's transaction.
func InitializeNativeMCPOwnerPolicy(ctx context.Context, tx *sql.Tx, id, owner string) error {
	var mode AccessMode
	var revision int64
	var raw sql.NullString
	e := tx.QueryRowContext(ctx, `SELECT p.mode,p.revision,v.policy_json
		FROM resource_access_policies p LEFT JOIN resource_access_policy_versions v
		ON v.resource_kind=p.resource_kind AND v.resource_id=p.resource_id AND v.revision=p.revision
		WHERE p.resource_kind=? AND p.resource_id=?`, MCPServer, id).Scan(&mode, &revision, &raw)
	if e != nil {
		return dbError("new Direct MCP policy", e)
	}
	if !raw.Valid {
		return internal("new Direct MCP policy", errors.New("bootstrap policy version missing"))
	}
	p, e := decodePolicy(raw.String, "new Direct MCP policy")
	if e != nil {
		return e
	}
	if mode != Enforced || p.Mode != mode || revision != 1 || p.Revision != revision ||
		p.Kind != MCPServer || p.ResourceID != id || len(p.Rules) != 0 {
		return core.Error{Kind: core.Conflict, Detail: "resource access policy is already initialized"}
	}
	p = ownerPolicy(MCPServer, id, owner, Legacy, OperationsFor(MCPServer), nil)
	p.Revision = revision + 1
	if e = ValidatePolicy(p); e != nil {
		return e
	}
	return writePolicy(ctx, tx, p, revision, AccessActor{RealUserID: owner})
}

func ownerPolicy(kind ResourceKind, id, owner string, mode AccessMode, operations, grantable []string) AccessPolicy {
	return AccessPolicy{
		Kind: kind, ResourceID: id, Mode: mode,
		Rules: []AccessRule{{
			ID: core.NewID(), SubjectKind: SubjectUser, SubjectID: owner, Effect: Allow,
			Operations: append([]string(nil), operations...), GrantableOperations: append([]string(nil), grantable...),
		}},
	}
}
