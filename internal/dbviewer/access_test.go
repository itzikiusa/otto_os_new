package dbviewer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/state"
)

func accessFixture(t *testing.T) (*dbAccess, *state.Store, connectionsrepo.Connection) {
	t.Helper()
	_, s := explorerFixture(t)
	for _, id := range []string{"alice", "bob", "root"} {
		_, e := s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES(?,?,'fixture-only',?,?, '2026-01-01T00:00:00Z')`, id, id, id, id == "root")
		mustOK(t, e)
		_, e = s.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability)VALUES(?,'database','view')`, id)
		mustOK(t, e)
	}
	_, e := s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','fixture','/fixture','2026-01-01T00:00:00Z')`)
	mustOK(t, e)
	_, e = s.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','alice','editor'),('w','bob','viewer')`)
	mustOK(t, e)
	r := connectionsrepo.New(s)
	c := mustValue(r.Create(context.Background(), connectionsrepo.NewConnection{WorkspaceID: testPtr("w"), Name: "fixture", Kind: connectionsrepo.Redis, Params: []byte(`{"host":"fixture.invalid"}`), CreatedBy: "alice"}))
	// Simulate a pre-0119 saved profile. New rows correctly receive the
	// migration trigger's enforced empty policy; existing profiles are Legacy.
	_, e = s.Writer.Exec(`DELETE FROM resource_access_policies WHERE resource_kind='connection' AND resource_id=?`, c.ID)
	mustOK(t, e)
	_, e = s.Writer.Exec(`DELETE FROM resource_access_policy_versions WHERE resource_kind='connection' AND resource_id=?`, c.ID)
	mustOK(t, e)
	return newDBAccess(s), s, c
}
func policyFor(conn, user string, ops []string, children *[]string) access.AccessPolicy {
	return access.AccessPolicy{Kind: access.Connection, ResourceID: conn, Mode: access.Enforced, Rules: []access.AccessRule{{ID: "allow", SubjectKind: access.SubjectUser, SubjectID: user, Effect: access.Allow, Operations: ops, Children: children}}}
}
func storePolicy(t *testing.T, s *state.Store, p access.AccessPolicy) access.AccessPolicy {
	t.Helper()
	repo := access.NewResourceAccessRepo(s)
	old := mustValue(repo.GetPolicy(context.Background(), access.Connection, p.ResourceID))
	return mustValue(repo.PutPolicy(context.Background(), p, old.Revision, access.AccessActor{RealUserID: "root"}))
}
func assertErrorKind(t *testing.T, e error, kind core.Kind, detail string) {
	t.Helper()
	var c core.Error
	if !errors.As(e, &c) || c.Kind != kind || !strings.Contains(c.Detail, detail) {
		t.Fatalf("wanted %v %q, got %v", kind, detail, e)
	}
}

func TestDBAccessLegacyAndFreshEnforcedUserMembershipFeature(t *testing.T) {
	a, s, c := accessFixture(t)
	ctx := context.Background()
	legacy := mustValue(a.policy(ctx, c.ID))
	if legacy.Mode != access.Legacy {
		t.Fatal(legacy)
	}
	// Legacy does not add service-layer account/member checks; HTTP is separate.
	mustOK(t, a.checkWith(ctx, c, legacy, "absent", nil, "db_query"))
	p := storePolicy(t, s, policyFor(c.ID, "bob", []string{"discover", "db_query"}, nil))
	mustOK(t, a.checkWith(ctx, c, p, "bob", nil, "db_query"))
	_, e := s.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='bob'`)
	mustOK(t, e)
	assertErrorKind(t, a.checkWith(ctx, c, p, "bob", nil, "db_query"), core.Forbidden, "account disabled")
	_, e = s.Writer.Exec(`UPDATE users SET disabled=0 WHERE id='bob'`)
	mustOK(t, e)
	_, e = s.Writer.Exec(`DELETE FROM workspace_members WHERE user_id='bob'`)
	mustOK(t, e)
	assertErrorKind(t, a.checkWith(ctx, c, p, "bob", nil, "db_query"), core.NotFound, "connection")
	_, e = s.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','bob','viewer')`)
	mustOK(t, e)
	_, e = s.Writer.Exec(`DELETE FROM user_feature_grants WHERE user_id='bob'`)
	mustOK(t, e)
	assertErrorKind(t, a.checkWith(ctx, c, p, "bob", nil, "db_query"), core.Forbidden, "Database feature access required")
}

func TestDBAccessDiscoverHideAndCanonicalRedisScope(t *testing.T) {
	a, s, c := accessFixture(t)
	ctx := context.Background()
	p := storePolicy(t, s, policyFor(c.ID, "bob", []string{"db_query"}, nil))
	assertErrorKind(t, a.checkWith(ctx, c, p, "bob", nil, "db_query"), core.NotFound, "connection")
	children := []string{"3"}
	p = storePolicy(t, s, policyFor(c.ID, "bob", []string{"discover", "db_query"}, &children))
	node := testPtr("kdb:003/key:fixture")
	child := accessChild(node)
	native := canonicalNode(node)
	if child == nil || *child != "3" || native == nil || *native != "kdb:3" {
		t.Fatalf("wrong scope %v %v", child, native)
	}
	mustOK(t, a.checkWith(ctx, c, p, "bob", child, "db_query"))
	assertErrorKind(t, a.checkWith(ctx, c, p, "bob", testPtr("0"), "db_query"), core.Forbidden, "no_matching_allow")
	allowed := mustValue(a.checkMany(ctx, c, p, "bob", []*string{child, testPtr("0"), nil}, "db_query"))
	if fmt.Sprint(allowed) != "[true false false]" {
		t.Fatal(allowed)
	}
	_, e := s.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='bob'`)
	mustOK(t, e)
	allowed = mustValue(a.checkMany(ctx, c, p, "bob", []*string{child, nil}, "db_query"))
	if fmt.Sprint(allowed) != "[false false]" {
		t.Fatal(allowed)
	}
}

func TestDBAccessCredentialSelectionMatchedRulesAmbiguityAndScopeRevision(t *testing.T) {
	a, s, c := accessFixture(t)
	ctx := context.Background()
	profiles := connectionsrepo.New(s)
	alternate := mustValue(profiles.Create(ctx, connectionsrepo.NewConnection{Name: "alternate", Kind: c.Kind, Params: c.Params, CreatedBy: "root"}))
	children := []string{"3"}
	p := policyFor(c.ID, "bob", []string{"discover", "db_query"}, &children)
	p.Rules[0].CredentialConnectionID = &alternate.ID
	p = storePolicy(t, s, p)
	selection := mustValue(a.credentialProfileWith(ctx, c, p, "bob", testPtr("3"), "db_query"))
	if selection.ID != alternate.ID || selection.Scope == nil || *selection.Scope != "bob:1:db_query:3:allow" {
		t.Fatal(selection)
	}
	// An unmatched rule must not introduce an alternate profile.
	p.Rules = append(p.Rules, access.AccessRule{ID: "unmatched", SubjectKind: access.SubjectUser, SubjectID: "alice", Effect: access.Allow, Operations: []string{"discover", "db_query"}})
	p = storePolicy(t, s, p)
	selection = mustValue(a.credentialProfileWith(ctx, c, p, "bob", testPtr("3"), "db_query"))
	if selection.ID != alternate.ID || !strings.HasPrefix(*selection.Scope, "bob:2:") {
		t.Fatal(selection)
	}
	p.Rules = append(p.Rules, access.AccessRule{ID: "primary", SubjectKind: access.SubjectUser, SubjectID: "bob", Effect: access.Allow, Operations: []string{"discover", "db_query"}, Children: &children})
	p = storePolicy(t, s, p)
	_, e := a.credentialProfileWith(ctx, c, p, "bob", testPtr("3"), "db_query")
	assertErrorKind(t, e, core.Forbidden, "native_scope_required: matching access rules select conflicting credential profiles")
	legacy := access.LegacyPolicy(access.Connection, c.ID)
	selection = mustValue(a.credentialProfileWith(ctx, c, legacy, "absent", nil, "db_query"))
	if selection.ID != c.ID || selection.Scope != nil {
		t.Fatal(selection)
	}
}
