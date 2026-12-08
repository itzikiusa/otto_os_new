package activityhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestSummaryActualManagerActivityAndOwnerScope(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "otto.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	_, e = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('alice','alice','x','Alice',0,'2026-01-01T00:00:00Z'),('bob','bob','x','Bob',0,'2026-01-01T00:00:00Z'),('admin','admin','x','Admin',0,'2026-01-01T00:00:00Z');INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w','Workspace','/fixture','2026-01-01T00:00:00Z');INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('w','alice','viewer'),('w','bob','editor'),('w','admin','admin')`)
	if e != nil {
		t.Fatal(e)
	}
	repo := activityrepo.New(store)
	sessions := sessionsrepo.New(store)
	manager := sessionmanager.New(sessions, nil, nil, sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir(), Activity: repo})
	if manager.ActivityRepository() != repo {
		t.Fatal("manager repository identity")
	}
	for _, user := range []string{"alice", "bob"} {
		s, e := sessions.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "w", Kind: sessionmodel.Agent, Provider: "fixture", Title: user, CWD: "/fixture", CreatedBy: user, Meta: json.RawMessage(`{}`)})
		if e != nil {
			t.Fatal(e)
		}
		_, e = repo.ReplaceTasks(ctx, s.ID, "w", []activityrepo.NewTask{{Title: user, Status: activitymodel.TaskStatusInProgress}})
		if e != nil {
			t.Fatal(e)
		}
	}
	grants := access.NewGrantsRepo(store)
	for _, id := range []string{"alice", "bob", "admin"} {
		if e := grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
			t.Fatal(e)
		}
	}
	actor := auth.Context{}
	h, e := NewSummary(Options{Store: store, Manager: manager, Resolve: func(*http.Request) (auth.Context, error) {
		if actor.EffectiveUser.ID == "" {
			return actor, core.Error{Kind: core.Unauthorized}
		}
		return actor, nil
	}, Guard: func(r *http.Request, a auth.Context, _ string) error {
		return grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, access.View, "requires agents:view")
	}})
	if e != nil {
		t.Fatal(e)
	}
	request := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	if w := request("GET", "/api/v1/workspaces/w/activity/summary"); w.Code != 401 {
		t.Fatalf("anonymous%d %s", w.Code, w.Body.String())
	}
	for _, user := range []string{"alice", "bob", "admin", "root"} {
		actor.EffectiveUser = identity.User{ID: user, IsRoot: user == "root"}
		w := request("GET", "/api/v1/workspaces/w/activity/summary")
		if w.Code != 200 {
			t.Fatalf("%s%d %s", user, w.Code, w.Body.String())
		}
		var rows []activitymodel.SessionActivitySummary
		if e = json.Unmarshal(w.Body.Bytes(), &rows); e != nil {
			t.Fatal(e)
		}
		want := 1
		if user == "admin" || user == "root" {
			want = 2
		}
		if len(rows) != want {
			t.Fatalf("%s summary count%d want%d", user, len(rows), want)
		}
		for _, v := range rows {
			if v.Total != 1 || v.Done != 0 || v.InProgress == nil {
				t.Fatalf("realaggregate %+v", v)
			}
			if want == 1 && *v.InProgress != user {
				t.Fatalf("foreignuser data %+v", v)
			}
		}
	}
	if w := request("HEAD", "/api/v1/workspaces/w/activity/summary"); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatalf("HEAD%d %s", w.Code, w.Body.String())
	}
	if w := request("POST", "/api/v1/workspaces/w/activity/summary"); w.Code != 405 {
		t.Fatal(w.Code)
	}
	actor.EffectiveUser = identity.User{ID: "stranger"}
	if w := request("GET", "/api/v1/workspaces/w/activity/summary"); w.Code != 403 {
		t.Fatalf("nonmember%d", w.Code)
	}
	other, e := state.Open(ctx, filepath.Join(t.TempDir(), "other.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	if _, e = NewSummary(Options{Store: other, Manager: manager, Resolve: h.o.Resolve, Guard: h.o.Guard}); e == nil {
		t.Fatal("foreign activityStore accepted")
	}
	absent := sessionmanager.New(sessions, nil, nil, sessionmanager.Options{Home: t.TempDir()})
	if absent.ActivityRepository() != nil {
		t.Fatal("optional nil must remain nil")
	}
	if _, e = NewSummary(Options{Store: store, Manager: absent, Resolve: h.o.Resolve, Guard: h.o.Guard}); e == nil {
		t.Fatal("missingactivity accepted")
	}
}
