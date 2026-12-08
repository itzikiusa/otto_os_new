package resourceaccess

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/state"
)

func ptr[T any](v T) *T { return &v }
func row(meta string, conn *string) sessionmodel.Session {
	return sessionmodel.Session{Meta: json.RawMessage(meta), ConnectionID: conn}
}
func TestBindingSourcePrecedenceAndChildIdentity(t *testing.T) {
	for _, tt := range []struct {
		meta           string
		conn           *string
		kind           access.ResourceKind
		id, op         string
		child          *string
		valid, invalid bool
	}{
		{`{"k8s":{"cluster_id":"k","ns":"","mode":"k9s"},"aws":{"account_id":"a"},"source":"db_assist"}`, ptr("c"), access.K8sCluster, "k", "k9s", ptr("namespace:"), true, false},
		{`{"k8s":null,"aws":{"account_id":"a"}}`, ptr("c"), "", "", "", nil, false, true},
		{`{"aws":{},"source":"db_assist","connection_id":"d"}`, ptr("c"), "", "", "", nil, false, true},
		{`{"aws":{"account_id":""}}`, nil, access.AWSAccount, "", "configure", nil, true, false},
		{`{"source":"db_assist","connection_id":"d"}`, ptr(""), access.Connection, "", "shell", nil, true, false},
		{`{"source":"db_assist","connection_id":"d","resource_node":"kdb:4/db:/db:later"}`, nil, access.Connection, "d", "db_query", ptr(""), true, false},
		{`{"source":"db_assist","connection_id":"d","resource_node":"/x:y/kdb:4/"}`, nil, access.Connection, "d", "db_query", ptr("4"), true, false},
		{`{"source":"db_assist","connection_id":"d","resource_node":"bare:name"}`, nil, access.Connection, "d", "db_query", ptr("bare:name"), true, false},
		{`{"source":"db_assist"}`, nil, "", "", "", nil, false, true},
		{`{"source":"other"}`, nil, "", "", "", nil, false, false},
		{`null`, nil, "", "", "", nil, false, false},
	} {
		s := row(tt.meta, tt.conn)
		b, ok := Binding(s)
		if ok != tt.valid || ResourceBound(s) != tt.valid {
			t.Fatalf("%s valid=%v %+v", tt.meta, ok, b)
		}
		if ok && (b.Resource.Kind != tt.kind || b.Resource.ID != tt.id || b.Operation != tt.op || !reflect.DeepEqual(b.Resource.Child, tt.child)) {
			t.Fatalf("%s: %+v", tt.meta, b)
		}
		if invalidBinding(s) != tt.invalid {
			t.Fatalf("invalid %s", tt.meta)
		}
	}
}
func fixture(t *testing.T) (context.Context, *state.Store, *Checker, identity.User) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "resources.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	sql(t, s, `INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('u','u','fixture','u',0,'2026-01-01T00:00:00Z')`)
	u, e := identity.New(s).Get(ctx, "u")
	if e != nil {
		t.Fatal(e)
	}
	return ctx, s, New(s), u
}
func sql(t *testing.T, s *state.Store, q string, args ...any) {
	t.Helper()
	if _, e := s.Writer.Exec(q, args...); e != nil {
		t.Fatal(e)
	}
}
func kind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var c core.Error
	if !errors.As(e, &c) || c.Kind != k {
		t.Fatalf("want %v got %v", k, e)
	}
}
func grants(t *testing.T, s *state.Store, gs ...access.Grant) {
	t.Helper()
	if e := access.NewGrantsRepo(s).SetGrants(context.Background(), "u", gs); e != nil {
		t.Fatal(e)
	}
}
func connection(t *testing.T, s *state.Store, ws *string) string {
	t.Helper()
	c, e := connectionsrepo.New(s).Create(context.Background(), connectionsrepo.NewConnection{Name: "fixture", Kind: connectionsrepo.Mysql, Params: json.RawMessage(`{}`), CreatedBy: "u", WorkspaceID: ws})
	if e != nil {
		t.Fatal(e)
	}
	return c.ID
}
func policy(t *testing.T, s *state.Store, k access.ResourceKind, id string, rules ...access.AccessRule) {
	t.Helper()
	repo := access.NewResourceAccessRepo(s)
	p, e := repo.GetPolicy(context.Background(), k, id)
	if e != nil {
		t.Fatal(e)
	}
	_, e = repo.PutPolicy(context.Background(), access.AccessPolicy{Kind: k, ResourceID: id, Mode: access.Enforced, Rules: rules}, p.Revision, access.AccessActor{RealUserID: "u"})
	if e != nil {
		t.Fatal(e)
	}
}
func legacy(t *testing.T, s *state.Store, k access.ResourceKind, id string) {
	t.Helper()
	r := access.NewResourceAccessRepo(s)
	p, e := r.GetPolicy(context.Background(), k, id)
	if e != nil {
		t.Fatal(e)
	}
	p.Mode = access.Legacy
	p.Rules = nil
	if _, e = r.PutPolicy(context.Background(), p, p.Revision, access.AccessActor{RealUserID: "u"}); e != nil {
		t.Fatal(e)
	}
}
func allow(id string, ops []string, children *[]string) access.AccessRule {
	return access.AccessRule{ID: id, SubjectKind: access.SubjectUser, SubjectID: "u", Effect: access.Allow, Operations: ops, Children: children}
}
func TestConnectionsPageRevocationDisabledAndListOrder(t *testing.T) {
	ctx, s, c, u := fixture(t)
	open := connection(t, s, nil)
	legacy(t, s, access.Connection, open)
	revoked := connection(t, s, nil)
	policy(t, s, access.Connection, revoked)
	grants(t, s, access.Grant{Feature: access.Connections, Capability: access.Edit})
	plain := row(`{}`, nil)
	plain.ID = "plain"
	a := row(`{}`, ptr(open))
	a.ID = "open"
	b := row(`{}`, ptr(revoked))
	b.ID = "revoked"
	input := []sessionmodel.Session{plain, a, b, a, plain}
	want := []sessionmodel.Session{plain, a, a, plain}
	if got := c.CheckMany(ctx, u, input); !reflect.DeepEqual(got, want) {
		t.Fatalf("list %+v", got)
	}
	grants(t, s, access.Grant{Feature: access.Connections, Capability: access.View})
	kind(t, c.Check(ctx, u, a), core.Forbidden)
	policy(t, s, access.Connection, open, allow("shell", []string{"discover", "shell"}, nil))
	if e := c.Check(ctx, u, a); e != nil {
		t.Fatal(e)
	}
	grants(t, s)
	kind(t, c.Check(ctx, u, a), core.Forbidden)
	sql(t, s, `UPDATE users SET disabled=1 WHERE id='u'`)
	if got := c.CheckMany(ctx, u, input); !reflect.DeepEqual(got, []sessionmodel.Session{plain, plain}) {
		t.Fatal(got)
	}
	if e := c.Check(ctx, identity.User{ID: "absent", Disabled: true}, plain); e != nil {
		t.Fatal(e)
	}
	kind(t, c.Check(ctx, u, row(`{"k8s":null}`, nil)), core.Forbidden)
}
func TestConnectionWorkspaceAndDBHostAgentAxis(t *testing.T) {
	ctx, s, c, u := fixture(t)
	sql(t, s, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','w','/fixture','2026-01-01T00:00:00Z')`)
	id := connection(t, s, ptr("w"))
	legacy(t, s, access.Connection, id)
	grants(t, s, access.Grant{Feature: access.Connections, Capability: access.Edit}, access.Grant{Feature: access.Database, Capability: access.Edit}, access.Grant{Feature: access.Agents, Capability: access.View})
	shell := row(`{}`, ptr(id))
	kind(t, c.Check(ctx, u, shell), core.NotFound)
	sql(t, s, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','u','viewer')`)
	if e := c.Check(ctx, u, shell); e != nil {
		t.Fatal(e)
	}
	db := row(`{"source":"db_assist","connection_id":"`+id+`","resource_node":"db:shop/table:x"}`, nil)
	kind(t, c.Check(ctx, u, db), core.Forbidden)
	grants(t, s, access.Grant{Feature: access.Database, Capability: access.Edit}, access.Grant{Feature: access.Agents, Capability: access.Edit})
	if e := c.Check(ctx, u, db); e != nil {
		t.Fatal(e)
	}
}
func TestKubernetesNamespaceMemoAndK9sFullScope(t *testing.T) {
	ctx, s, c, u := fixture(t)
	sql(t, s, `INSERT INTO k8s_clusters(id,name,source,context_name,created_by,created_at,updated_at)VALUES('k','fixture','kubeconfig','fixture','u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	grants(t, s, access.Grant{Feature: access.Kubernetes, Capability: access.Edit})
	policy(t, s, access.K8sCluster, "k", allow("discover", []string{"discover"}, nil), allow("a", []string{"exec"}, ptr([]string{"namespace:a"})))
	a := row(`{"k8s":{"cluster_id":"k","ns":"a"}}`, nil)
	b := row(`{"k8s":{"cluster_id":"k","ns":"b"}}`, nil)
	for _, input := range [][]sessionmodel.Session{{a, b}, {b, a}} {
		if got := c.CheckMany(ctx, u, input); !reflect.DeepEqual(got, []sessionmodel.Session{a}) {
			t.Fatal(got)
		}
	}
	if e := c.Check(ctx, u, row(`{"k8s":{"cluster_id":"k","ns":"  a  "}}`, nil)); e != nil {
		t.Fatal(e)
	}
	kind(t, c.Check(ctx, u, row(`{"k8s":{"cluster_id":"k","ns":"Bad_Name"}}`, nil)), core.Invalid)
	k9s := row(`{"k8s":{"cluster_id":"k","mode":"k9s"}}`, nil)
	policy(t, s, access.K8sCluster, "k", allow("full", []string{"discover", "k9s"}, nil))
	kind(t, c.Check(ctx, u, k9s), core.Forbidden)
	policy(t, s, access.K8sCluster, "k", allow("full", access.OperationsFor(access.K8sCluster), nil))
	if e := c.Check(ctx, u, k9s); e != nil {
		t.Fatal(e)
	}
}
func TestAWSDiscoverAndConfigureAreIndependent(t *testing.T) {
	ctx, s, c, u := fixture(t)
	sql(t, s, `INSERT INTO aws_accounts(id,name,auth_mode,created_by,created_at,updated_at)VALUES('a','fixture','profile','u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	grants(t, s, access.Grant{Feature: access.Aws, Capability: access.View})
	a := row(`{"aws":{"account_id":"a"}}`, nil)
	legacy(t, s, access.AWSAccount, "a")
	kind(t, c.Check(ctx, u, a), core.Forbidden)
	policy(t, s, access.AWSAccount, "a", allow("configure", []string{"configure"}, nil))
	kind(t, c.Check(ctx, u, a), core.NotFound)
	policy(t, s, access.AWSAccount, "a", allow("full", []string{"discover", "configure"}, nil))
	if e := c.Check(ctx, u, a); e != nil {
		t.Fatal(e)
	}
	sql(t, s, `UPDATE users SET disabled=1 WHERE id='u'`)
	u.IsRoot = true
	kind(t, c.Check(ctx, u, a), core.Forbidden)
}

// check_k9s always checks unrestricted cluster scope, ignoring even a malformed
// namespace stored alongside the terminal metadata.
func TestK9sIgnoresNamespaceMetadata(t *testing.T) {
	ctx, s, c, u := fixture(t)
	sql(t, s, `INSERT INTO k8s_clusters(id,name,source,context_name,created_by,created_at,updated_at)VALUES('k','fixture','kubeconfig','fixture','u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	grants(t, s, access.Grant{Feature: access.Kubernetes, Capability: access.View})
	policy(t, s, access.K8sCluster, "k", allow("full", access.OperationsFor(access.K8sCluster), nil))
	if e := c.Check(ctx, u, row(`{"k8s":{"cluster_id":"k","mode":"k9s","ns":"Bad_Name"}}`, nil)); e != nil {
		t.Fatal(e)
	}
}
