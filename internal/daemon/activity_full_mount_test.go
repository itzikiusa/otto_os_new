package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/activityhttp"
	"otto/internal/activityrepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"testing"
)

// Coordinator executes before/after actual app activation. No child is started.
func TestIntegratedActivityFullRealTaskWriteAndPublicTokenGate(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	root, rootToken := seedAccount(t, f, "activity-full-root", true)
	alice, aliceToken := seedAccount(t, f, "activity-full-alice", false)
	bob, bobToken := seedAccount(t, f, "activity-full-bob", false)
	ctx := context.Background()
	ws, e := workspaces.New(f.store).Create(ctx, "Activity full", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, u := range []string{alice.ID, bob.ID} {
		if e = workspaces.New(f.store).SetMember(ctx, ws.ID, u, workspaces.Editor); e != nil {
			t.Fatal(e)
		}
		if e = f.app.grants.SetGrants(ctx, u, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	s, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: alice.ID, Kind: sessionmodel.Agent, Provider: "fixture-not-started", Title: "Owned", CWD: t.TempDir(), Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws.ID + "/sessions/" + s.ID + "/tasks"
	status(t, call(t, f.app.handler, "PUT", path, `{"tasks":[]}`, "", nil), 401)
	status(t, call(t, f.app.handler, "PUT", path, `{"tasks":[{"title":"persisted actual","status":"pending"}]}`, aliceToken, nil), 200)
	status(t, call(t, f.app.handler, "PUT", path, `{"tasks":[]}`, bobToken, nil), 403)
	rows, e := activityrepo.New(f.store).ListTasks(ctx, s.ID)
	if e != nil || len(rows) != 1 || rows[0].Title != "persisted actual" {
		t.Fatal("nonowner altered actual task", rows, e)
	}
	status(t, call(t, f.app.handler, "PUT", path, `{"tasks":[]}`, rootToken, nil), 200)
	for _, path := range []string{activityhttp.ClaudeIngestPath, activityhttp.CodexIngestPath} {
		status(t, call(t, f.app.handler, "POST", path, `{}`, "", nil), 204)
	}
}
