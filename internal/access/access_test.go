package access

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
)

func fixture(t *testing.T) (*state.Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "access.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	for _, id := range []string{"alice", "bob", "root"} {
		if _, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES(?,?,'fixture',?,?,'2026-01-01T00:00:00Z')`, id, id, id, id == "root"); e != nil {
			t.Fatal(e)
		}
	}
	return s, ctx
}
func user(id string) identity.User { return identity.User{ID: id, IsRoot: id == "root"} }
func kind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var v core.Error
	if !errors.As(e, &v) || v.Kind != k {
		t.Fatalf("kind %v got %v", k, e)
	}
}
func exec(t *testing.T, s *state.Store, q string, args ...any) {
	t.Helper()
	if _, e := s.Writer.Exec(q, args...); e != nil {
		t.Fatal(e)
	}
}
func TestClosedFeatureCapabilityAndRoleCatalogs(t *testing.T) {
	names := strings.Fields("agents connections database git issues product swarm api_client workflows channels skill_eval skills insights usage self_improvement context settings users canvas design proof_pack mcp mission_control scheduled_tasks run_with_otto browser aws aws_s3 aws_sqs aws_ec2 aws_athena aws_eks aws_rds kubernetes containers ci")
	if len(Features()) != len(names) {
		t.Fatal("feature catalogue incomplete")
	}
	for i, name := range names {
		v, ok := ParseFeature(name)
		if !ok || v.String() != name || Features()[i] != v {
			t.Fatal(name)
		}
	}
	if v, ok := ParseFeature("jenkins"); !ok || v != Ci {
		t.Fatal("legacy Jenkins grant alias was lost")
	}
	if _, ok := ParseFeature("Agents"); ok {
		t.Fatal("unknown feature accepted")
	}
	for i, name := range []string{"none", "view", "edit", "admin"} {
		v, ok := ParseCapability(name)
		if !ok || int(v) != i || v.String() != name {
			t.Fatal(name)
		}
	}
	if !(None < View && View < Edit && Edit < Admin) {
		t.Fatal("capability ordering")
	}
	if _, ok := ParseCapability("Admin"); ok {
		t.Fatal("unknown capability")
	}
	for _, x := range []struct {
		role auth.Role
		cap  Capability
	}{{auth.Viewer, View}, {auth.Editor, Edit}, {auth.Admin, Admin}} {
		if CapabilityForRole(x.role) != x.cap {
			t.Fatal(x)
		}
	}
	for _, family := range []ResourceKind{Connection, MCPServer, AWSAccount, K8sCluster} {
		if len(OperationsFor(family)) == 0 {
			t.Fatal(family)
		}
		for _, op := range OperationsFor(family) {
			if e := ValidateOperation(family, op); e != nil {
				t.Fatal(e)
			}
		}
		kind(t, ValidateOperation(family, "typo"), core.Invalid)
	}
}

type invalidator struct{ calls atomic.Int32 }

func (i *invalidator) InvalidateUser(string) { i.calls.Add(1) }
func TestGrantsReplaceRollbackCacheAndPlugins(t *testing.T) {
	s, ctx := fixture(t)
	inv := &invalidator{}
	cache := NewGrantCache()
	repo := NewGrantsRepo(s).WithInvalidator(inv).WithCache(cache)
	if c, e := repo.CapabilityOf(ctx, user("alice"), Database); e != nil || c != None {
		t.Fatal(c, e)
	}
	if e := repo.SetGrants(ctx, "alice", []Grant{{Database, View}, {Git, Edit}, {Users, None}}); e != nil {
		t.Fatal(e)
	}
	if c, e := repo.CapabilityOf(ctx, user("alice"), Git); e != nil || c != Edit {
		t.Fatal(c, e)
	}
	loads := cache.Loads()
	if c, e := repo.CapabilityOf(ctx, user("alice"), Agents); e != nil || c != None || cache.Loads() != loads {
		t.Fatal("single feature fill", c, e)
	}
	all, e := repo.GrantsFor(ctx, "alice")
	if e != nil || !reflect.DeepEqual(all, []Grant{{Database, View}, {Git, Edit}}) {
		t.Fatal(all, e)
	}
	if e = repo.SetGrants(ctx, "alice", []Grant{{Git, View}, {Git, Edit}}); e == nil {
		t.Fatal("duplicate failed to roll back")
	}
	if c, e := repo.CapabilityOf(ctx, user("alice"), Git); e != nil || c != Edit {
		t.Fatal("rollback lost grants")
	}
	if inv.calls.Load() != 1 {
		t.Fatal("failed update invalidated")
	}
	if e = repo.SetPluginGrants(ctx, "alice", []PluginGrant{{"z", Edit}, {"a", View}, {"ignored", None}}); e != nil {
		t.Fatal(e)
	}
	pg, e := repo.PluginGrantsFor(ctx, "alice")
	if e != nil || len(pg) != 2 || pg[0].Plugin != "a" {
		t.Fatal(pg, e)
	}
	if c, e := repo.CapabilityOfPlugin(ctx, user("alice"), "z"); e != nil || c != Edit {
		t.Fatal(c, e)
	}
	if e = repo.SetGrants(ctx, "alice", nil); e != nil {
		t.Fatal(e)
	}
	if c, e := repo.CapabilityOf(ctx, user("alice"), Git); e != nil || c != None {
		t.Fatal("stale grant", c, e)
	}
	kind(t, repo.CheckGlobal(ctx, user("alice"), Connections, View, "need connection view"), core.Forbidden)
	if c, e := repo.CapabilityOf(ctx, user("root"), Settings); e != nil || c != Admin {
		t.Fatal(c, e)
	}
	if e = repo.CheckGlobal(ctx, user("root"), Connections, Admin, "denied"); e != nil {
		t.Fatal(e)
	}
	if e = repo.SetPluginGrants(ctx, "alice", nil); e != nil {
		t.Fatal(e)
	}
	if c, e := repo.CapabilityOfPlugin(ctx, user("alice"), "z"); e != nil || c != None {
		t.Fatal("stale plugin", c, e)
	}
}
func TestGrantCacheExpiryAndRacingInvalidation(t *testing.T) {
	cache := NewGrantCache()
	started := cache.Generation()
	cache.InvalidateUser("alice")
	cache.Store("alice", started, map[string]string{"git": "admin"}, nil)
	if _, hit := cache.Lookup("alice", "git", false); hit {
		t.Fatal("stale fill cached")
	}
	cache.Store("alice", cache.Generation(), map[string]string{}, nil)
	if v, hit := cache.Lookup("alice", "git", false); !hit || v != nil {
		t.Fatal("cached absence missing")
	}
	cache.Clear()
	if _, hit := cache.Lookup("alice", "git", false); hit {
		t.Fatal("clear failed")
	}
}
func TestWorkspaceAndPrivateSessionOwnership(t *testing.T) {
	s, ctx := fixture(t)
	roles := NewRoleChecker(s)
	if e := roles.Check(ctx, user("alice"), "scratch", auth.Editor); e != nil {
		t.Fatal(e)
	}
	kind(t, roles.Check(ctx, user("alice"), "scratch", auth.Admin), core.Forbidden)
	kind(t, roles.Check(ctx, user("alice"), "unknown", auth.Viewer), core.Forbidden)
	if e := roles.Check(ctx, user("root"), "unknown", auth.Admin); e != nil {
		t.Fatal(e)
	}
	if !SessionOwnerOrAdmin(ctx, roles, user("alice"), "scratch", "alice") || SessionOwnerOrAdmin(ctx, roles, user("bob"), "scratch", "alice") {
		t.Fatal("scratch privacy")
	}
	exec(t, s, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','W','/fixture','2026-01-01T00:00:00Z')`)
	exec(t, s, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','bob','admin')`)
	if !SessionOwnerOrAdmin(ctx, roles, user("bob"), "w", "alice") {
		t.Fatal("workspace admin denied")
	}
	// Root withholding is a separate write axis, not a reason to bypass resource
	// denies or impersonate the real token owner for ordinary authorization.
	withheld := auth.WithRequestCredential(ctx, auth.RequestCredential{Agent: true, RootWithheld: true})
	if auth.RootAuthority(withheld, user("root")) {
		t.Fatal("root ceiling lost")
	}
}
func policy(rules ...AccessRule) AccessPolicy {
	return AccessPolicy{Kind: Connection, ResourceID: "c", Mode: Enforced, Rules: rules}
}
func rule(id string, effect RuleEffect, ops ...string) AccessRule {
	return AccessRule{ID: id, SubjectKind: SubjectUser, SubjectID: "alice", Effect: effect, Operations: ops, GrantableOperations: []string{}}
}
func decision(t *testing.T, p AccessPolicy, child *string, op string, want bool, reason string) {
	t.Helper()
	d, e := EvaluatePolicy("alice", false, false, nil, p, ResourceRef{Kind: Connection, ID: "c", Child: child}, op)
	if e != nil || d.Allowed != want || d.Reason != reason {
		t.Fatalf("decision %+v %v wanted %v/%s", d, e, want, reason)
	}
}
func str(s string) *string { return &s }
func TestDenyWinsDiscoveryAndExactChildren(t *testing.T) {
	allow := rule("allow", Allow, "discover", "db_query")
	deny := rule("deny", Deny, "db_query")
	decision(t, policy(allow, deny), nil, "db_query", false, "explicit_deny")
	decision(t, policy(rule("q", Allow, "db_query")), nil, "db_query", false, "discover_required")
	scoped := allow
	children := []string{"database-a"}
	scoped.Children = &children
	decision(t, policy(scoped), nil, "discover", true, "explicit_allow")
	decision(t, policy(scoped), str("database-a"), "db_query", true, "explicit_allow")
	decision(t, policy(scoped), str("database-b"), "db_query", false, "no_matching_allow")
	decision(t, policy(scoped), nil, "db_query", false, "no_matching_allow")
	deny.Children = &children
	decision(t, policy(allow, deny), nil, "db_query", false, "explicit_deny")
	scopedDeny := rule("deny-child", Deny, "discover")
	scopedDeny.Children = &children
	decision(t, policy(scoped, scopedDeny), nil, "discover", false, "explicit_deny")
	legacy := LegacyPolicy(Connection, "c")
	decision(t, legacy, nil, "db_query", true, "legacy_access")
	d, e := EvaluatePolicy("root", true, true, nil, legacy, ResourceRef{Kind: Connection, ID: "c"}, "discover")
	if e != nil || d.Allowed || d.Reason != "user_disabled" {
		t.Fatal(d, e)
	}
	_, e = EvaluatePolicy("root", true, false, nil, legacy, ResourceRef{Kind: Connection, ID: "c"}, "typo")
	kind(t, e, core.Invalid)
}
func TestPolicyValidation(t *testing.T) {
	for _, p := range []AccessPolicy{
		policy(rule("same", Allow, "discover"), rule("same", Allow, "discover")), policy(rule("", Allow, "discover")), policy(rule("a", Allow, "typo")), policy(rule("a", Allow)),
	} {
		kind(t, ValidatePolicy(p), core.Invalid)
	}
	p := policy(rule("a", Allow, "discover"))
	p.Rules[0].GrantableOperations = []string{"db_query"}
	kind(t, ValidatePolicy(p), core.Invalid)
	p = policy(rule("a", Deny, "discover"))
	p.Rules[0].GrantableOperations = []string{"discover"}
	kind(t, ValidatePolicy(p), core.Invalid)
	for _, children := range [][]string{{}, {""}, {"a", "a"}} {
		p = policy(rule("a", Allow, "discover"))
		p.Rules[0].Children = &children
		kind(t, ValidatePolicy(p), core.Invalid)
	}
	p = policy(rule("a", Deny, "discover"))
	p.Rules[0].CredentialConnectionID = str("credential-ref")
	kind(t, ValidatePolicy(p), core.Invalid)
}
func TestGroupsRolesPolicyCASAndAudit(t *testing.T) {
	s, ctx := fixture(t)
	repo := NewResourceAccessRepo(s)
	actor := AccessActor{RealUserID: "root", EffectiveUserID: str("alice")}
	g, e := repo.CreateGroup(ctx, " Team ", str("desc"), actor)
	if e != nil || g.Name != "Team" {
		t.Fatal(g, e)
	}
	_, e = repo.CreateGroup(ctx, "Team", nil, actor)
	kind(t, e, core.Conflict)
	groups, e := repo.ListGroups(ctx)
	if e != nil || len(groups) != 1 {
		t.Fatal(groups, e)
	}
	if e = repo.AddGroupMember(ctx, g.ID, "alice", actor); e != nil {
		t.Fatal(e)
	}
	if e = repo.AddGroupMember(ctx, g.ID, "alice", actor); e != nil {
		t.Fatal(e)
	}
	members, e := repo.GroupMembers(ctx, g.ID)
	if e != nil || !reflect.DeepEqual(members, []string{"alice"}) {
		t.Fatal(members, e)
	}
	mine, e := repo.GroupsForUser(ctx, "alice")
	if e != nil || len(mine) != 1 {
		t.Fatal(mine, e)
	}
	g, e = repo.UpdateGroup(ctx, g.ID, "Changed", nil, actor)
	if e != nil || g.Description != nil {
		t.Fatal(g, e)
	}
	role, e := repo.CreateRole(ctx, " Reader ", nil, Connection, []string{"discover", "db_query"}, []string{"db_query"}, actor)
	if e != nil || role.Name != "Reader" {
		t.Fatal(role, e)
	}
	role, e = repo.UpdateRole(ctx, role.ID, "Read", str("new"), Connection, []string{"discover"}, nil, actor)
	if e != nil || len(role.Operations) != 1 {
		t.Fatal(role, e)
	}
	rs, e := repo.ListRoles(ctx)
	if e != nil || len(rs) != 1 {
		t.Fatal(rs, e)
	}
	legacy, e := repo.GetPolicy(ctx, Connection, "c")
	if e != nil || legacy.Revision != 0 || legacy.Mode != Legacy {
		t.Fatal(legacy, e)
	}
	// The source permits policy heads before resource creation, while live
	// authorization must still fail closed on resource existence.
	p, e := repo.PutPolicy(ctx, policy(rule("a", Allow, "discover", "db_query")), 0, actor)
	if e != nil || p.Revision != 1 {
		t.Fatal(p, e)
	}
	_, e = repo.GetLivePolicy(ctx, Connection, "c")
	kind(t, e, core.NotFound)
	_, e = repo.PutPolicy(ctx, p, 0, actor)
	kind(t, e, core.Conflict)
	p.Rules[0].Operations = []string{"discover"}
	p2, e := repo.PutPolicy(ctx, p, 1, actor)
	if e != nil || p2.Revision != 2 {
		t.Fatal(p2, e)
	}
	old, e := repo.GetPolicyVersion(ctx, Connection, "c", 1)
	if e != nil || len(old.Rules[0].Operations) != 2 {
		t.Fatal("immutable history", old, e)
	}
	ids, e := repo.EnforcedIDs(ctx, Connection)
	if e != nil || !ids["c"] {
		t.Fatal(ids, e)
	}
	bad := policy(rule("bad", Allow, "discover"))
	bad.ResourceID = "bad"
	bad.Rules[0].SubjectID = "missing"
	_, e = repo.PutPolicy(ctx, bad, 0, actor)
	kind(t, e, core.Invalid)
	got, e := repo.GetPolicy(ctx, Connection, "bad")
	if e != nil || got.Revision != 0 {
		t.Fatal("failed transaction changed head")
	}
	var detail string
	if e = s.Reader.QueryRow(`SELECT detail FROM audit_log WHERE action='resource_access.policy_update' ORDER BY ts DESC LIMIT 1`).Scan(&detail); e != nil || !strings.Contains(detail, `"effective_user_id":"alice"`) {
		t.Fatal("audit identity", detail, e)
	}
	if e = repo.RemoveGroupMember(ctx, g.ID, "alice", actor); e != nil {
		t.Fatal(e)
	}
	if e = repo.DeleteGroup(ctx, g.ID, actor); e != nil {
		t.Fatal(e)
	}
	kind(t, repo.DeleteGroup(ctx, g.ID, actor), core.NotFound)
	if e = repo.DeleteRole(ctx, role.ID, actor); e != nil {
		t.Fatal(e)
	}
	kind(t, repo.DeleteRole(ctx, role.ID, actor), core.NotFound)
}
func TestLiveResourceOwnerInitializationAndImmediateGroupRemoval(t *testing.T) {
	s, ctx := fixture(t)
	repo := NewResourceAccessRepo(s)
	actor := AccessActor{RealUserID: "root"}
	exec(t, s, `INSERT INTO connections(id,name,kind,params_json,created_by,created_at)VALUES('c','C','mysql','{}','alice','2026-01-01T00:00:00Z')`)
	p, e := repo.GetLivePolicy(ctx, Connection, "c")
	if e != nil || p.Mode != Enforced || p.Revision != 1 || len(p.Rules) != 0 {
		t.Fatal("new rows must fail closed", p, e)
	}
	p, e = repo.InitializeOwnerPolicy(ctx, Connection, "c", "alice", []string{"discover", "db_query"}, []string{"db_query"}, actor)
	if e != nil || p.Revision != 2 {
		t.Fatal(p, e)
	}
	_, e = repo.InitializeOwnerPolicy(ctx, Connection, "c", "alice", []string{"discover"}, nil, actor)
	kind(t, e, core.Conflict)
	service := NewResourceAccess(s)
	if e = service.Check(ctx, user("alice"), ResourceRef{Kind: Connection, ID: "c"}, "db_query"); e != nil {
		t.Fatal(e)
	}
	g, e := repo.CreateGroup(ctx, "Team", nil, actor)
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.AddGroupMember(ctx, g.ID, "bob", actor); e != nil {
		t.Fatal(e)
	}
	p.Rules = append(p.Rules, AccessRule{ID: "group", SubjectKind: SubjectGroup, SubjectID: g.ID, Effect: Allow, Operations: []string{"discover", "db_query"}, GrantableOperations: []string{}})
	if _, e = repo.PutPolicy(ctx, p, p.Revision, actor); e != nil {
		t.Fatal(e)
	}
	if e = service.Check(ctx, user("bob"), ResourceRef{Kind: Connection, ID: "c"}, "db_query"); e != nil {
		t.Fatal(e)
	}
	if e = repo.RemoveGroupMember(ctx, g.ID, "bob", actor); e != nil {
		t.Fatal(e)
	}
	kind(t, service.Check(ctx, user("bob"), ResourceRef{Kind: Connection, ID: "c"}, "db_query"), core.Forbidden)
	exec(t, s, `DELETE FROM connections WHERE id='c'`)
	_, e = service.Evaluate(ctx, user("root"), ResourceRef{Kind: Connection, ID: "c"}, "discover")
	kind(t, e, core.NotFound)
}
func TestAuditFailureRollsBackMutation(t *testing.T) {
	s, ctx := fixture(t)
	exec(t, s, `CREATE TRIGGER fixture_audit_fail BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT,'fixture audit failure'); END`)
	repo := NewResourceAccessRepo(s)
	_, e := repo.CreateGroup(ctx, "NoAuditNoGroup", nil, AccessActor{RealUserID: "root"})
	kind(t, e, core.Internal)
	all, e := repo.ListGroups(ctx)
	if e != nil || len(all) != 0 {
		t.Fatal("group escaped failed audit transaction")
	}
}

func TestGrantCacheExactTTLBoundary(t *testing.T) {
	c := NewGrantCache()
	clock := time.Now()
	c.now = func() time.Time { return clock }
	c.Store("alice", c.Generation(), map[string]string{"git": "edit"}, nil)
	clock = clock.Add(10 * time.Second)
	if _, hit := c.Lookup("alice", "git", false); !hit {
		t.Fatal("source accepts exact TTL boundary")
	}
	clock = clock.Add(time.Nanosecond)
	if _, hit := c.Lookup("alice", "git", false); hit {
		t.Fatal("expired cache entry survived")
	}
}
func TestPolicyJSONSerdeStrictness(t *testing.T) {
	for _, raw := range []string{`{}`, `{"kind":"connection","resource_id":"c","mode":"enforced","revision":0,"rules":null}`, `{"kind":"connection","resource_id":"c","mode":"other","revision":0,"rules":[]}`, `{"kind":"connection","resource_id":"c","mode":"enforced","revision":0,"revision":1,"rules":[]}`, `{"kind":"connection","resource_id":"c","mode":"enforced","revision":0,"rules":[{"id":"r","subject_kind":"user","subject_id":"alice","effect":"allow","operations":[null],"grantable_operations":[]}]}`} {
		var p AccessPolicy
		if e := json.Unmarshal([]byte(raw), &p); e == nil {
			t.Fatalf("invalid source policy accepted: %s", raw)
		}
	}
}

func TestResourceTransportModelsRequireSourceFields(t *testing.T) {
	for _, target := range []any{&ResourceRef{}, &AccessActor{}, &AccessGroup{}, &AccessRole{}, &AccessDecision{}} {
		if e := json.Unmarshal([]byte(`{}`), target); e == nil {
			t.Fatalf("missing required fields accepted by %T", target)
		}
	}
}

func TestChronoAccessSQLAndSerdeTimestamps(t *testing.T) {
	s, ctx := fixture(t)
	r := NewResourceAccessRepo(s)
	g, e := r.CreateGroup(ctx, "Chrono", nil, AccessActor{RealUserID: "root"})
	if e != nil {
		t.Fatal(e)
	}
	exec(t, s, `UPDATE access_groups SET created_at='2016-07-08t05:05:60.250+02:00' WHERE id=?`, g.ID)
	got, e := r.GetGroup(ctx, g.ID)
	if e != nil {
		t.Fatal("source SQL leap timestamp rejected", e)
	}
	raw, e := json.Marshal(got)
	if e != nil || !strings.Contains(string(raw), `"created_at":"2016-07-08T03:05:60.250Z"`) {
		t.Fatal("leap identity/format", string(raw), e)
	}
	var role AccessRole
	e = json.Unmarshal([]byte(`{"id":"r","name":"R","kind":"connection","operations":["discover"],"grantable_operations":[],"created_at":"+10000-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00.250Z"}`), &role)
	if e != nil {
		t.Fatal("serde extended year rejected", e)
	}
	raw, e = json.Marshal(role)
	if e != nil || !strings.Contains(string(raw), `.250Z`) {
		t.Fatal("source AutoSi precision", string(raw), e)
	}
	exec(t, s, `UPDATE access_groups SET created_at='+10000-01-01T00:00:00Z' WHERE id=?`, g.ID)
	_, e = r.GetGroup(ctx, g.ID)
	kind(t, e, core.Internal)
}

func TestSerdeAccessPositionalUnicodeAndUnitEnums(t *testing.T) {
	var p AccessPolicy
	if e := json.Unmarshal([]byte(`["connection","c","enforced",0,[["r","user","alice","allow",["discover"],null,[]]]]`), &p); e != nil || len(p.Rules) != 1 {
		t.Fatal("source positional nested policy", e)
	}
	var actor AccessActor
	if e := json.Unmarshal([]byte(`["root",null]`), &actor); e != nil {
		t.Fatal("source positional actor", e)
	}
	if e := json.Unmarshal([]byte(`["root"]`), &actor); e == nil {
		t.Fatal("missing positional Option slot accepted")
	}
	for _, raw := range []string{`{"kind":"connection","resource_id":"\ud800","mode":"enforced","revision":0,"rules":[]}`, `{"kind":"connection","resource_id":"c","mode":"enforced","revision":0,"rules":[{"id":"r","subject_kind":"user","subject_id":"alice","effect":"allow","operations":["disco\ud800ver"],"grantable_operations":[]}]}`} {
		if e := json.Unmarshal([]byte(raw), &p); e == nil {
			t.Fatal("malformed known policy Unicode accepted")
		}
	}
	if e := json.Unmarshal([]byte(`{"kind":"connection","resource_id":"c","mode":"enforced","revision":0,"rules":[{"id":"r","subject_kind":"user","subject_id":"alice","effect":"allow","operations":["discover"],"grantable_operations":[],"ignored":"\ud800"}]}`), &p); e != nil {
		t.Fatal("nested unknown field must use IgnoredAny", e)
	}
	for _, target := range []any{new(Feature), new(Capability), new(ResourceKind), new(SubjectKind), new(RuleEffect), new(AccessMode)} {
		raw := `{"connection":null}`
		switch target.(type) {
		case *Feature:
			raw = `{"database":null}`
		case *Capability:
			raw = `{"view":null}`
		case *SubjectKind:
			raw = `{"user":null}`
		case *RuleEffect:
			raw = `{"allow":null}`
		case *AccessMode:
			raw = `{"enforced":null}`
		}
		if e := json.Unmarshal([]byte(raw), target); e != nil {
			t.Fatalf("source enum map %T: %v", target, e)
		}
	}
}

func TestRoleStoredStringArraysRejectInvalidSerdeUnicode(t *testing.T) {
	s, ctx := fixture(t)
	r := NewResourceAccessRepo(s)
	role, e := r.CreateRole(ctx, "Strict", nil, Connection, []string{"discover"}, nil, AccessActor{RealUserID: "root"})
	if e != nil {
		t.Fatal(e)
	}
	exec(t, s, `UPDATE access_roles SET operations_json='["discover","\ud800"]' WHERE id=?`, role.ID)
	_, e = r.GetRole(ctx, role.ID)
	kind(t, e, core.Internal)
	_, e = r.ListRoles(ctx)
	kind(t, e, core.Internal)
}
