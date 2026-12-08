// Package resourceaccess preserves resource restrictions on session listing,
// terminal attachment and periodic reauthorization. It does not execute providers.
package resourceaccess

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/state"
)

// BoundResource is the source resource_sessions binding, before provider-specific
// child normalization. In particular, absent and explicitly empty children differ.
type BoundResource struct {
	Resource  access.ResourceRef
	Operation string
}

func object(raw json.RawMessage) map[string]json.RawMessage {
	var out map[string]json.RawMessage
	_ = json.Unmarshal(raw, &out)
	return out
}
func text(raw json.RawMessage) (string, bool) {
	var out *string
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return "", false
	}
	return *out, true
}
func child(v string) *string { return &v }

// Binding shares one classifier with ResourceBound. A present malformed cloud
// binding prevents fallback to another resource (including ConnectionID).
func Binding(s sessionmodel.Session) (BoundResource, bool) {
	m := object(s.Meta)
	if raw, ok := m["k8s"]; ok {
		k := object(raw)
		id, ok := text(k["cluster_id"])
		if !ok {
			return BoundResource{}, false
		}
		op := "exec"
		if mode, _ := text(k["mode"]); mode == "k9s" {
			op = "k9s"
		}
		var ns *string
		if v, ok := text(k["ns"]); ok {
			ns = child("namespace:" + v)
		}
		return BoundResource{access.ResourceRef{Kind: access.K8sCluster, ID: id, Child: ns}, op}, true
	}
	if raw, ok := m["aws"]; ok {
		id, ok := text(object(raw)["account_id"])
		if !ok {
			return BoundResource{}, false
		}
		return BoundResource{access.ResourceRef{Kind: access.AWSAccount, ID: id}, "configure"}, true
	}
	if s.ConnectionID != nil {
		return BoundResource{access.ResourceRef{Kind: access.Connection, ID: *s.ConnectionID}, "shell"}, true
	}
	if source, _ := text(m["source"]); source == "db_assist" {
		id, ok := text(m["connection_id"])
		if !ok {
			return BoundResource{}, false
		}
		var db *string
		if node, ok := text(m["resource_node"]); ok && node != "" {
			db = child(nodeDatabase(node))
		}
		return BoundResource{access.ResourceRef{Kind: access.Connection, ID: id, Child: db}, "db_query"}, true
	}
	return BoundResource{}, false
}

// nodeDatabase mirrors NodePath.parse/get: first db wins even when empty, then
// first kdb, then the original string. This is not the DB execution node parser.
func nodeDatabase(node string) string {
	for _, kind := range []string{"db", "kdb"} {
		for _, seg := range strings.Split(node, "/") {
			if seg == "" {
				continue
			}
			k, v, _ := strings.Cut(seg, ":")
			if k == kind {
				return v
			}
		}
	}
	return node
}
func ResourceBound(s sessionmodel.Session) bool { _, ok := Binding(s); return ok }
func invalidBinding(s sessionmodel.Session) bool {
	if _, ok := Binding(s); ok {
		return false
	}
	m := object(s.Meta)
	_, k := m["k8s"]
	_, a := m["aws"]
	source, _ := text(m["source"])
	return k || a || source == "db_assist"
}

// Checker borrows the caller's store. Every check reads current permissions;
// CheckMany's memoization is confined to that single call.
type Checker struct {
	users       *identity.Repo
	policies    *access.ResourceAccessRepo
	grants      *access.GrantsRepo
	resources   *access.ResourceAccess
	connections *connectionsrepo.ConnectionsRepo
	roles       *access.RoleChecker
}

func New(store *state.Store) *Checker {
	return &Checker{identity.New(store), access.NewResourceAccessRepo(store), access.NewGrantsRepo(store), access.NewResourceAccess(store), connectionsrepo.New(store), access.NewRoleChecker(store)}
}
func forbidden(detail string) error { return core.Error{Kind: core.Forbidden, Detail: detail} }
func (c *Checker) Check(ctx context.Context, user identity.User, s sessionmodel.Session) error {
	b, ok := Binding(s)
	if !ok {
		if invalidBinding(s) {
			return forbidden("invalid resource session binding")
		}
		return nil
	}
	current, e := c.users.Get(ctx, user.ID)
	if e != nil {
		return e
	}
	return c.checkBound(ctx, current, b)
}
func (c *Checker) checkPage(ctx context.Context, user identity.User, b BoundResource) error {
	p, e := c.policies.GetLivePolicy(ctx, b.Resource.Kind, b.Resource.ID)
	if e != nil {
		return e
	}
	feature := access.Connections
	switch b.Resource.Kind {
	case access.K8sCluster:
		feature = access.Kubernetes
	case access.AWSAccount:
		feature = access.Aws
	case access.MCPServer:
		feature = access.Mcp
	case access.Connection:
		if b.Operation == "db_query" {
			feature = access.Database
		}
	}
	need := access.View
	if p.Mode == access.Legacy {
		need = access.Edit
	}
	return c.grants.CheckGlobal(ctx, user, feature, need, "resource page or legacy execution access is disabled")
}
func (c *Checker) checkBound(ctx context.Context, user identity.User, b BoundResource) error {
	if user.Disabled {
		return forbidden("account disabled")
	}
	if e := c.checkPage(ctx, user, b); e != nil {
		return e
	}
	if b.Operation == "db_query" {
		if e := c.grants.CheckGlobal(ctx, user, access.Agents, access.Edit, "DB Assistant host-agent access was revoked"); e != nil {
			return e
		}
	}
	switch b.Resource.Kind {
	case access.K8sCluster:
		if b.Operation == "k9s" {
			r := b.Resource
			r.Child = nil
			for _, op := range []string{"k9s", "workloads_view", "resources_view", "secrets_view", "logs", "metrics", "exec", "apply", "scale", "restart", "delete"} {
				if e := c.checkCloud(ctx, user, r, op); e != nil {
					return e
				}
			}
			return nil
		}
		return c.checkCloud(ctx, user, b.Resource, b.Operation)
	case access.AWSAccount:
		return c.checkCloud(ctx, user, b.Resource, b.Operation)
	case access.Connection:
		conn, e := c.connections.Get(ctx, b.Resource.ID)
		if e != nil {
			return e
		}
		feature := access.Connections
		if b.Operation == "db_query" {
			feature = access.Database
		}
		if e := c.grants.CheckGlobal(ctx, user, feature, access.View, "resource page access is disabled"); e != nil {
			return e
		}
		if conn.WorkspaceID != nil {
			role, e := c.roles.RoleOf(ctx, user, *conn.WorkspaceID)
			if e != nil {
				return e
			}
			if role == nil {
				return core.Error{Kind: core.NotFound, Detail: "connection"}
			}
		}
		return c.resources.Check(ctx, user, b.Resource, b.Operation)
	default:
		return forbidden("invalid resource session binding")
	}
}
func (c *Checker) allowedCloud(ctx context.Context, user identity.User, r access.ResourceRef, operation string) (bool, error) {
	feature := access.Aws
	if r.Kind == access.K8sCluster {
		feature = access.Kubernetes
	}
	cap, e := c.grants.CapabilityOf(ctx, user, feature)
	if e != nil {
		return false, e
	}
	if cap < access.View {
		return false, nil
	}
	if r.Kind == access.K8sCluster && r.Child != nil {
		ns := strings.TrimSpace(strings.TrimPrefix(*r.Child, "namespace:"))
		if ns == "" {
			r.Child = nil
		} else {
			valid := len(ns) <= 63 && !strings.HasPrefix(ns, "-") && !strings.HasSuffix(ns, "-")
			for i := 0; i < len(ns); i++ {
				v := ns[i]
				valid = valid && (v >= 'a' && v <= 'z' || v >= '0' && v <= '9' || v == '-')
			}
			if !valid {
				return false, core.Error{Kind: core.Invalid, Detail: "invalid Kubernetes namespace"}
			}
			r.Child = child("namespace:" + ns)
		}
	}
	d, e := c.resources.Evaluate(ctx, user, r, operation)
	if e != nil {
		var typed core.Error
		if errors.As(e, &typed) && typed.Kind == core.NotFound {
			return false, nil
		}
		return false, e
	}
	return d.Allowed, nil
}
func (c *Checker) checkCloud(ctx context.Context, user identity.User, r access.ResourceRef, operation string) error {
	discover := r
	discover.Child = nil
	ok, e := c.allowedCloud(ctx, user, discover, "discover")
	if e != nil {
		return e
	}
	if !ok {
		detail := "AWS account"
		if r.Kind == access.K8sCluster {
			detail = "Kubernetes cluster"
		}
		return core.Error{Kind: core.NotFound, Detail: detail}
	}
	ok, e = c.allowedCloud(ctx, user, r, operation)
	if e != nil {
		return e
	}
	if ok {
		return nil
	}
	if r.Kind == access.K8sCluster {
		return forbidden("cluster does not allow " + operation + " for this namespace")
	}
	return forbidden("AWS account does not allow " + operation)
}

// CheckMany keeps input order and duplicates. It loads the current user once,
// memoizing failures as well as success per exact kind/id/child/operation tuple.
func (c *Checker) CheckMany(ctx context.Context, user identity.User, input []sessionmodel.Session) []sessionmodel.Session {
	type key struct {
		kind          access.ResourceKind
		id, child, op string
		hasChild      bool
	}
	memo := map[key]bool{}
	var current identity.User
	var loadErr error
	loaded := false
	out := make([]sessionmodel.Session, 0, len(input))
	for _, s := range input {
		b, ok := Binding(s)
		if !ok {
			if c.Check(ctx, user, s) == nil {
				out = append(out, s)
			}
			continue
		}
		if !loaded {
			current, loadErr = c.users.Get(ctx, user.ID)
			loaded = true
		}
		k := key{kind: b.Resource.Kind, id: b.Resource.ID, op: b.Operation, hasChild: b.Resource.Child != nil}
		if b.Resource.Child != nil {
			k.child = *b.Resource.Child
		}
		allowed, seen := memo[k]
		if !seen {
			allowed = loadErr == nil && c.checkBound(ctx, current, b) == nil
			memo[k] = allowed
		}
		if allowed {
			out = append(out, s)
		}
	}
	return out
}
