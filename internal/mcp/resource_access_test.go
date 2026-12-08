package mcp_test

import (
	"context"
	"fmt"
	"otto/internal/access"
	"otto/internal/identity"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSourceMCPResourceBatchMatchesSingleAndVisibleTools(t *testing.T) {
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, id := range []string{"root", "bob", "eve"} {
		_, err = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES(?,?, 'fixture',?,?,'2026-01-01T00:00:00Z')`, id, id, id, id == "root")
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, sql := range []string{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','fixture','/outside/workspace','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('ws','bob','editor')`, `INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('bob','mcp','view')`} {
		if _, err = store.Writer.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	server, err := mcprepo.NewRegistry(store).Create(ctx, mcp.NewServerRow{WorkspaceID: "ws", Name: "fixture", Transport: "stdio", CreatedBy: "root", Enabled: true, InjectionRisk: "medium", DefaultToolAccess: "allow"})
	if err != nil {
		t.Fatal(err)
	}
	tools := mcprepo.NewTools(store)
	discovered := []mcp.DiscoveredTool{}
	for i := 0; i < 6; i++ {
		discovered = append(discovered, mcp.DiscoveredTool{Name: fmt.Sprintf("t%d", i), RiskLabel: "read", InjectionRisk: "low", InputSchema: map[string]any{}, Annotations: map[string]any{}})
	}
	if err = tools.UpsertDiscovered(ctx, server.ID, discovered); err != nil {
		t.Fatal(err)
	}
	repo := access.NewResourceAccessRepo(store)
	policy, err := repo.GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	children := []string{"t1", "t2", "t3"}
	t4 := []string{"t4"}
	t2 := []string{"t2"}
	rule := func(id string, ops []string, children *[]string, effect access.RuleEffect) access.AccessRule {
		return access.AccessRule{ID: id, SubjectKind: access.SubjectUser, SubjectID: "bob", Effect: effect, Operations: ops, Children: children, GrantableOperations: []string{}}
	}
	policy.Rules = []access.AccessRule{rule("a", []string{"discover", "invoke"}, &children, access.Allow), rule("b", []string{"configure"}, &t4, access.Allow), rule("c", []string{"invoke"}, &t2, access.Deny), rule("d", []string{"discover"}, nil, access.Allow)}
	policy, err = repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"})
	if err != nil {
		t.Fatal(err)
	}
	authorizer := mcp.NewResourceAuthorizer(store, tools)
	users := []identity.User{{ID: "root", IsRoot: true}, {ID: "bob"}, {ID: "eve"}, {ID: "bob", Disabled: true}}
	for _, user := range users {
		var checks []mcp.ResourceCheck
		var single []bool
		var expected []string
		for i := 0; i < 6; i++ {
			name := fmt.Sprintf("t%d", i)
			var v []bool
			for _, op := range []string{"discover", "invoke", "configure"} {
				allowed, err := authorizer.ResourceAllowed(ctx, server, user, op, &name)
				if err != nil {
					t.Fatal(err)
				}
				single = append(single, allowed)
				v = append(v, allowed)
				checks = append(checks, mcp.ResourceCheck{Operation: op, Child: &name})
			}
			if v[0] && (v[1] || v[2]) {
				expected = append(expected, name)
			}
		}
		allowed, err := authorizer.ResourceAllowed(ctx, server, user, "discover", nil)
		if err != nil {
			t.Fatal(err)
		}
		single = append(single, allowed)
		checks = append(checks, mcp.ResourceCheck{Operation: "discover"})
		batch, err := authorizer.AllowedUnder(ctx, &mcp.CallerAccess{}, policy, server, user, checks)
		if err != nil || !reflect.DeepEqual(single, batch) {
			t.Fatal(user.ID, single, batch, err)
		}
		visible, err := authorizer.VisibleTools(ctx, server, user)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range visible {
			names = append(names, tool.Name)
		}
		if !reflect.DeepEqual(names, expected) {
			t.Fatal(user.ID, names, expected)
		}
	}
	// A tool enable flag is unrelated to visibility: resource authorization
	// controls listing and may retain disabled tools for an authorized config UI.
	first, err := tools.GetByName(ctx, server.ID, "t1")
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err = tools.Patch(ctx, first.ID, mcprepo.ToolPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	visible, err := authorizer.VisibleTools(ctx, server, identity.User{ID: "bob"})
	if err != nil || len(visible) != 3 || visible[0].Name != "t1" || visible[0].Enabled {
		t.Fatal(visible, err)
	}
	policy.Mode = access.Legacy
	policy.Rules = nil
	if _, err = repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}
	for _, user := range users {
		visible, err := authorizer.VisibleTools(ctx, server, user)
		if err != nil {
			t.Fatal(err)
		}
		want := 6
		if user.Disabled {
			want = 0
		}
		if len(visible) != want {
			t.Fatal(user.ID, len(visible), want)
		}
	}
	if err = mcprepo.NewRegistry(store).Delete(ctx, server.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = authorizer.ResourceAllowed(ctx, server, users[0], "discover", nil); err == nil {
		t.Fatal("deleted resource authorized from stale descriptor")
	}
}
