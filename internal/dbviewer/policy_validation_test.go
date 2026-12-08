package dbviewer

import (
	"context"
	"testing"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

type policyNativeProbe struct {
	*resolutionDriver
	calls  int
	grants []model.NativeGrant
}

func (d *policyNativeProbe) NativeGrants(context.Context, model.Config) ([]model.NativeGrant, error) {
	d.calls++
	return d.grants, nil
}
func policyValidationFixture(t *testing.T) (*Service, string, *policyNativeProbe) {
	t.Helper()
	s, _, c, base := resolutionFixture(t)
	base.engine = model.Postgres
	probe := &policyNativeProbe{resolutionDriver: base}
	s.registry.drivers[model.Postgres] = probe
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='postgres' WHERE id=?`, c.ID)
	mustOK(t, e)
	return s, c.ID, probe
}
func TestCandidatePolicyValidationRequiresFreshRootAndPreservesOwnerExemption(t *testing.T) {
	s, id, probe := policyValidationFixture(t)
	ctx := context.Background()
	candidate := policyFor(id, "alice", []string{"discover", "db_query"}, nil)
	assertErrorKind(t, s.ValidateAccessPolicy(ctx, candidate, "alice"), core.Forbidden, "root must verify native credential setup")
	mustOK(t, s.ValidateAccessPolicy(ctx, candidate, "root"))
	if probe.calls != 0 {
		t.Fatal("owner primary was treated as delegated native credentials")
	}
	_, e := s.pool.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='root'`)
	mustOK(t, e)
	assertErrorKind(t, s.ValidateAccessPolicy(ctx, candidate, "root"), core.Forbidden, "root must verify native credential setup")
	mustOK(t, s.ValidateAccessPolicy(ctx, access.LegacyPolicy(access.Connection, "missing"), "missing"))
}
func TestCandidateNativeCeilingAllowsApprovedChangeButExplicitDenyWins(t *testing.T) {
	s, id, probe := policyValidationFixture(t)
	ctx := context.Background()
	children := []string{"app"}
	candidate := policyFor(id, "bob", []string{"discover", "change_execute"}, &children)
	probe.grants = []model.NativeGrant{{Child: "app", Operation: "db_data"}}
	mustOK(t, s.ValidateAccessPolicy(ctx, candidate, "root"))
	if probe.calls != 1 {
		t.Fatal("native evidence not inspected")
	}
	candidate.Rules = append(candidate.Rules, access.AccessRule{ID: "deny", SubjectKind: access.SubjectUser, SubjectID: "bob", Effect: access.Deny, Operations: []string{"db_data"}, Children: &children})
	assertErrorKind(t, s.ValidateAccessPolicy(ctx, candidate, "root"), core.Forbidden, "native credential privileges exceed a candidate user's effective scope")
	candidate.Rules = candidate.Rules[:1]
	probe.grants = []model.NativeGrant{{Child: "other", Operation: "db_query"}}
	assertErrorKind(t, s.ValidateAccessPolicy(ctx, candidate, "root"), core.Forbidden, "native credential privileges exceed a candidate user's effective scope")
}
func TestCandidateValidationRejectsConflictingProfilesAndUnsupportedDelegatedEngine(t *testing.T) {
	s, id, probe := policyValidationFixture(t)
	ctx := context.Background()
	logical := mustValue(s.connections.Get(ctx, id))
	alternate := mustValue(s.connections.Create(ctx, connectionsrepo.NewConnection{Name: "alternate", Kind: logical.Kind, Params: logical.Params, CreatedBy: "root"}))
	children := []string{"app"}
	candidate := policyFor(id, "bob", []string{"discover", "db_query"}, &children)
	second := candidate.Rules[0]
	second.ID = "alternate"
	second.CredentialConnectionID = &alternate.ID
	candidate.Rules = append(candidate.Rules, second)
	probe.grants = []model.NativeGrant{{Child: "app", Operation: "db_query"}}
	assertErrorKind(t, s.ValidateAccessPolicy(ctx, candidate, "root"), core.Forbidden, "candidate rules select conflicting credential profiles")
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='redis' WHERE id=?`, id)
	mustOK(t, e)
	candidate = policyFor(id, "bob", []string{"discover", "db_query"}, nil)
	assertErrorKind(t, s.ValidateAccessPolicy(ctx, candidate, "root"), core.Forbidden, "restricted script execution is unsupported for this engine")
}
func TestCandidateValidationDeduplicatesExpandedGroupSubjectProfilePairs(t *testing.T) {
	s, id, probe := policyValidationFixture(t)
	ctx := context.Background()
	repo := access.NewResourceAccessRepo(s.pool)
	actor := access.AccessActor{RealUserID: "root"}
	group := mustValue(repo.CreateGroup(ctx, "fixture-group", nil, actor))
	mustOK(t, repo.AddGroupMember(ctx, group.ID, "bob", actor))
	p := policyFor(id, "bob", []string{"discover", "db_query"}, nil)
	second := p.Rules[0]
	second.ID = "group"
	second.SubjectKind = access.SubjectGroup
	second.SubjectID = group.ID
	p.Rules = append(p.Rules, second)
	probe.grants = []model.NativeGrant{{Child: "app", Operation: "db_query"}}
	mustOK(t, s.ValidateAccessPolicy(ctx, p, "root"))
	if probe.calls != 1 {
		t.Fatal("duplicate subject/profile native probes", probe.calls)
	}
}
