package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"testing"
)

// Root executes this actual-app fixture; it uses only private SQLite/tasks and
// source auth tokens, never starts a provider or native child.
func TestIntegratedActivitySummaryRealTasksAndOwnerIsolation(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	root, rootToken := seedAccount(t, f, "activity-summary-root", true)
	alice, aliceToken := seedAccount(t, f, "activity-summary-alice", false)
	bob, bobToken := seedAccount(t, f, "activity-summary-bob", false)
	ctx := context.Background()
	ws, e := workspaces.New(f.store).Create(ctx, "Private Activity", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, u := range []string{alice.ID, bob.ID} {
		if e = workspaces.New(f.store).SetMember(ctx, ws.ID, u, workspaces.Editor); e != nil {
			t.Fatal(e)
		}
		if e = f.app.grants.SetGrants(ctx, u, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
			t.Fatal(e)
		}
	}
	repo := activityrepo.New(f.store)
	ids := map[string]string{}
	for _, u := range []string{alice.ID, bob.ID} {
		s, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: u, Kind: sessionmodel.Agent, Provider: "fixture-not-started", Title: u, CWD: t.TempDir(), Meta: json.RawMessage(`{}`)})
		if e != nil {
			t.Fatal(e)
		}
		ids[u] = s.ID
		_, e = repo.ReplaceTasks(ctx, s.ID, ws.ID, []activityrepo.NewTask{{Title: "done " + u, Status: activitymodel.TaskStatusCompleted}, {Title: "active " + u, Status: activitymodel.TaskStatusInProgress}})
		if e != nil {
			t.Fatal(e)
		}
	}
	path := "/api/v1/workspaces/" + ws.ID + "/activity/summary"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	for _, tc := range []struct {
		name, token, user string
		count             int
	}{{"root", rootToken, "", 2}, {"alice", aliceToken, alice.ID, 1}, {"bob", bobToken, bob.ID, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			w := call(t, f.app.handler, "GET", path, "", tc.token, nil)
			status(t, w, 200)
			var rows []activitymodel.SessionActivitySummary
			if e = json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != tc.count {
				t.Fatalf("aggregate %+v %v", rows, e)
			}
			for _, r := range rows {
				if r.Total != 2 || r.Done != 1 || r.InProgress == nil {
					t.Fatalf("persisted tasks not reflected %+v", r)
				}
				if tc.user != "" && (r.SessionID != ids[tc.user] || *r.InProgress != "active "+tc.user) {
					t.Fatalf("cross-user data %+v", r)
				}
			}
		})
	}
}
