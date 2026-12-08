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
	"otto/internal/identity"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

type sourceIsolation struct {
	actor   auth.Context
	manager *sessionmanager.Manager
	store   *state.Store
	repo    *activityrepo.Repo
	grants  *access.GrantsRepo
	ids     map[string]string
}

func sourceIsolationFixture(t *testing.T, members map[string]string) *sourceIsolation {
	t.Helper()
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "otto.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	_, e = store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('ws1','Workspace','/fixture','2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	f := &sourceIsolation{store: store, repo: activityrepo.New(store), grants: access.NewGrantsRepo(store), ids: map[string]string{}}
	sessions := sessionsrepo.New(store)
	for id, role := range members {
		_, e = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES(?,?,?,?,0,'2026-01-01T00:00:00Z')`, id, id, "x", id)
		if e != nil {
			t.Fatal(e)
		}
		_, e = store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('ws1',?,?)`, id, role)
		if e != nil {
			t.Fatal(e)
		}
		if e = f.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	f.manager = sessionmanager.New(sessions, nil, nil, sessionmanager.Options{Home: t.TempDir(), Activity: f.repo})
	return f
}
func (f *sourceIsolation) session(t *testing.T, user string) string {
	t.Helper()
	s, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "ws1", CreatedBy: user, Kind: sessionmodel.Agent, Provider: "claude", Title: "Agent", CWD: "/fixture", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	f.ids[user] = s.ID
	return s.ID
}
func (f *sourceIsolation) options() Options {
	return Options{Store: f.store, Manager: f.manager, Resolve: func(*http.Request) (auth.Context, error) { return f.actor, nil }, Guard: func(r *http.Request, a auth.Context, pattern string) error {
		need := access.Edit
		if r.Method == "GET" || pattern == SummaryPattern {
			need = access.View
		}
		return f.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
	}}
}
func sourceIsolationPredicate(t *testing.T, line int, ok bool) {
	t.Helper()
	if !ok {
		t.Fatalf("activity_isolation.rs:%d predicate", line)
	}
}
func TestSourceActivityIsolationReadsAndSummary(t *testing.T) {
	t.Run("non_owner_editor_forbidden_on_trail", func(t *testing.T) {
		f := sourceIsolationFixture(t, map[string]string{"alice": "editor", "bob": "editor"})
		sid := f.session(t, "alice")
		f.actor.EffectiveUser = identity.User{ID: "bob"}
		h, e := NewSessionRoutes(f.options())
		if e != nil {
			t.Fatal(e)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/workspaces/ws1/sessions/"+sid+"/trail", nil))
		sourceIsolationPredicate(t, 235, w.Code == 403)
	})
	t.Run("owner_admin_root_can_read_trail", func(t *testing.T) {
		f := sourceIsolationFixture(t, map[string]string{"alice": "viewer", "carol": "admin"})
		sid := f.session(t, "alice")
		h, e := NewSessionRoutes(f.options())
		if e != nil {
			t.Fatal(e)
		}
		for _, u := range []identity.User{{ID: "alice"}, {ID: "carol"}, {ID: "root_usr", IsRoot: true}} {
			f.actor.EffectiveUser = u
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/workspaces/ws1/sessions/"+sid+"/trail", nil))
			sourceIsolationPredicate(t, 263, w.Code != 403)
		}
	})
	t.Run("non_owner_editor_forbidden_on_tasks", func(t *testing.T) {
		f := sourceIsolationFixture(t, map[string]string{"alice": "editor", "bob": "editor"})
		sid := f.session(t, "alice")
		f.actor.EffectiveUser = identity.User{ID: "bob"}
		h, e := NewSessionRoutes(f.options())
		if e != nil {
			t.Fatal(e)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/workspaces/ws1/sessions/"+sid+"/tasks", nil))
		sourceIsolationPredicate(t, 293, w.Code == 403)
	})
	t.Run("owner_admin_root_can_read_tasks", func(t *testing.T) {
		f := sourceIsolationFixture(t, map[string]string{"alice": "viewer", "carol": "admin"})
		sid := f.session(t, "alice")
		h, e := NewSessionRoutes(f.options())
		if e != nil {
			t.Fatal(e)
		}
		for _, u := range []identity.User{{ID: "alice"}, {ID: "carol"}, {ID: "root_usr", IsRoot: true}} {
			f.actor.EffectiveUser = u
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/workspaces/ws1/sessions/"+sid+"/tasks", nil))
			sourceIsolationPredicate(t, 321, w.Code != 403)
		}
	})
	summary := func(t *testing.T, f *sourceIsolation) []activitymodel.SessionActivitySummary {
		t.Helper()
		h, e := NewSummary(f.options())
		if e != nil {
			t.Fatal(e)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/workspaces/ws1/activity/summary", nil))
		sourceIsolationPredicate(t, 208, w.Code == 200)
		var rows []activitymodel.SessionActivitySummary
		if e = json.Unmarshal(w.Body.Bytes(), &rows); e != nil {
			t.Fatal(e)
		}
		return rows
	}
	seedTasks := func(t *testing.T, f *sourceIsolation) {
		t.Helper()
		for _, id := range []string{"alice", "bob"} {
			sid := f.session(t, id)
			if _, e := f.repo.ReplaceTasks(context.Background(), sid, "ws1", []activityrepo.NewTask{{Title: "task", Status: activitymodel.TaskStatusPending}}); e != nil {
				t.Fatal(e)
			}
		}
	}
	t.Run("non_admin_summary_excludes_other_users_sessions", func(t *testing.T) {
		f := sourceIsolationFixture(t, map[string]string{"alice": "editor", "bob": "editor"})
		seedTasks(t, f)
		f.actor.EffectiveUser = identity.User{ID: "bob"}
		rows := summary(t, f)
		sourceIsolationPredicate(t, 361, len(rows) == 1 && rows[0].SessionID == f.ids["bob"])
		containsAlice := false
		for _, r := range rows {
			containsAlice = containsAlice || r.SessionID == f.ids["alice"]
		}
		sourceIsolationPredicate(t, 366, !containsAlice)
	})
	t.Run("admin_and_root_see_full_summary", func(t *testing.T) {
		f := sourceIsolationFixture(t, map[string]string{"alice": "editor", "bob": "editor", "carol": "admin"})
		seedTasks(t, f)
		f.actor.EffectiveUser = identity.User{ID: "carol"}
		sourceIsolationPredicate(t, 396, len(summary(t, f)) == 2)
		f.actor.EffectiveUser = identity.User{ID: "root_usr", IsRoot: true}
		sourceIsolationPredicate(t, 405, len(summary(t, f)) == 2)
	})
}
