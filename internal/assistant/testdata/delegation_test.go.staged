package assistant

import (
	"context"
	"errors"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/personalagentsrepo"
	"otto/internal/workspaces"
	"testing"
)

func TestDelegationResolverUsesRealFeatureWorkspaceAndOwnerAuthorities(t *testing.T) {
	_, _, store, rootID, _ := threadsFixture(t)
	ctx := context.Background()
	people := identity.New(store)
	user, e := people.Create(ctx, "private-delegator", "unused-private-hash", "Delegator", false)
	if e != nil {
		t.Fatal(e)
	}
	wsrepo := workspaces.New(store)
	ws, e := wsrepo.Create(ctx, "Agent fixture", t.TempDir(), rootID)
	if e != nil {
		t.Fatal(e)
	}
	if e = wsrepo.SetMember(ctx, ws.ID, user.ID, workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	repo := personalagentsrepo.New(store)
	in := personalagentsrepo.NewPersonalAgentDefaults(ws.ID, "Shared name")
	in.CreatedBy = &rootID
	other, e := repo.Create(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	resolver, e := NewAgentResolver(store)
	if e != nil {
		t.Fatal(e)
	}
	_, e = resolver.Resolve(ctx, user, other.ID)
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.Forbidden || d.Detail != "delegating needs scheduled_tasks:edit" {
		t.Fatal("feature", e)
	}
	if e = access.NewGrantsRepo(store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	_, e = resolver.Resolve(ctx, user, other.ID)
	if !errors.As(e, &d) || d.Kind != core.Forbidden {
		t.Fatal("other owner", e)
	}
	in.CreatedBy = &user.ID
	own, e := repo.Create(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	resolved, e := resolver.Resolve(ctx, user, "Shared name")
	if e != nil || resolved.ID != own.ID {
		t.Fatal("same-name own preference", resolved, e)
	}
	in.CreatedBy = nil
	in.Name = "Ownerless"
	ownerless, e := repo.Create(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	resolved, e = resolver.Resolve(ctx, user, ownerless.ID)
	if e != nil || resolved.CreatedBy != nil {
		t.Fatal("resolver must not adopt preset", resolved, e)
	}
	if e = wsrepo.SetMember(ctx, ws.ID, user.ID, workspaces.Admin); e != nil {
		t.Fatal(e)
	}
	resolved, e = resolver.Resolve(ctx, user, other.ID)
	if e != nil || resolved.ID != other.ID {
		t.Fatal("workspace admin", resolved, e)
	}
	_, e = resolver.Resolve(ctx, user, "missing")
	if !errors.As(e, &d) || d.Kind != core.NotFound {
		t.Fatal("missing", e)
	}
}
