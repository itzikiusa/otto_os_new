package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"testing"
)

func TestActivitySummaryHostActualManagerAndAgentsAuthority(t *testing.T) {
	f := newProofHostFixture(t)
	repo := activityrepo.New(f.store)
	sessions := sessionsrepo.New(f.store)
	m := sessionmanager.New(sessions, nil, nil, sessionmanager.Options{Activity: repo, Home: t.TempDir(), DataDir: t.TempDir()})
	r, e := composeActivitySummary(context.Background(), f.store, f.tokens, f.policy, m)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	h := dispatchActivitySummary(http.NotFoundHandler(), r)
	path := "/api/v1/workspaces/" + f.workspace + "/activity/summary"
	if w := f.call(h, "GET", path, ""); w.Code != 200 || w.Body.String() != "[]" {
		t.Fatalf("actualempty%d %s", w.Code, w.Body.String())
	}
	alice, e := identity.New(f.store).Create(context.Background(), "activity-alice", "privatehash", "Alice", false)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.store.Writer.Exec("INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,'viewer')", f.workspace, alice.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.policy.grants.SetGrants(context.Background(), alice.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	s, e := sessions.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.workspace, Kind: sessionmodel.Agent, Provider: "fixture", CWD: t.TempDir(), Title: "actual", CreatedBy: alice.ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	_, e = repo.ReplaceTasks(context.Background(), s.ID, f.workspace, []activityrepo.NewTask{{Title: "real task", Status: activitymodel.TaskStatusInProgress}})
	if e != nil {
		t.Fatal(e)
	}
	call := func(a auth.Context, method string) *httptest.ResponseRecorder {
		q := f.request(method, path, "")
		q = q.WithContext(context.WithValue(q.Context(), resolvedFeatureKey{}, a))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		return w
	}
	actor := auth.Context{EffectiveUser: alice}
	for _, method := range []string{"GET", "HEAD"} {
		w := call(actor, method)
		if w.Code != 200 {
			t.Fatalf("AgentsView%s%d %s", method, w.Code, w.Body.String())
		}
		if method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal("HEADbody")
		}
		if method == "GET" {
			var rows []activitymodel.SessionActivitySummary
			if e = json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 1 || rows[0].InProgress == nil || *rows[0].InProgress != "real task" {
				t.Fatalf("actualsummary %+v %v", rows, e)
			}
		}
	}
	if e = f.policy.grants.SetGrants(context.Background(), alice.ID, nil); e != nil {
		t.Fatal(e)
	}
	if w := call(actor, "GET"); w.Code != 403 {
		t.Fatalf("Agentsdenied%d %s", w.Code, w.Body.String())
	}
	actor.MCPOnly = true
	if w := call(actor, "GET"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	actor.MCPOnly = false
	actor.Scope = &auth.SessionScope{SessionID: s.ID}
	if w := call(actor, "GET"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	q := httptest.NewRequest("GET", path, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, q)
	if w.Code != 401 {
		t.Fatalf("anonymous%d %s", w.Code, w.Body.String())
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if w = f.call(h, "GET", path, ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
	if rows, e := repo.ListTasks(context.Background(), s.ID); e != nil || len(rows) != 1 {
		t.Fatal("borrowedactivityclosed", e)
	}
}
