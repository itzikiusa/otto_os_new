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
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionActivitySourceOwnerIsolationAndAppend(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "otto.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	_, e = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('alice','alice','x','Alice',0,'2026-01-01T00:00:00Z'),('bob','bob','x','Bob',0,'2026-01-01T00:00:00Z'),('carol','carol','x','Carol',0,'2026-01-01T00:00:00Z');INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws1','Workspace','/fixture','2026-01-01T00:00:00Z');INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('ws1','alice','editor'),('ws1','bob','editor'),('ws1','carol','admin')`)
	if e != nil {
		t.Fatal(e)
	}
	repo := activityrepo.New(store)
	sessions := sessionsrepo.New(store)
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	sub := bus.Subscribe()
	defer sub.Close()
	m := sessionmanager.New(sessions, bus, nil, sessionmanager.Options{Activity: repo, Home: t.TempDir()})
	s, e := sessions.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "ws1", CreatedBy: "alice", Kind: sessionmodel.Agent, Provider: "fixture", CWD: "/fixture", Title: "actual", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	grants := access.NewGrantsRepo(store)
	for _, id := range []string{"alice", "bob", "carol"} {
		if e = grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	actor := auth.Context{EffectiveUser: identity.User{ID: "alice"}}
	h, e := NewSessionRoutes(Options{Store: store, Manager: m, Resolve: func(*http.Request) (auth.Context, error) { return actor, nil }, Guard: func(r *http.Request, a auth.Context, _ string) error {
		need := access.Edit
		if r.Method == "GET" {
			need = access.View
		}
		return grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
	}})
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/ws1/sessions/" + s.ID
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		q := httptest.NewRequest(method, path, strings.NewReader(body))
		q.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(w, q)
		return w
	}
	for _, user := range []string{"alice", "carol", "root"} {
		actor.EffectiveUser = identity.User{ID: user, IsRoot: user == "root"}
		for _, suffix := range []string{"/trail", "/tasks"} {
			if w := call("GET", base+suffix, ""); w.Code != 200 {
				t.Fatalf("source owner/admin/root %s%s%d %s", user, suffix, w.Code, w.Body.String())
			}
		}
	}
	actor.EffectiveUser = identity.User{ID: "bob"}
	for _, suffix := range []string{"/trail", "/tasks"} {
		if w := call("GET", base+suffix, ""); w.Code != 403 {
			t.Fatalf("source nonowner%s%d", suffix, w.Code)
		}
	}
	if w := call("POST", base+"/trail", `{"summary":"injected by bob"}`); w.Code != 403 {
		t.Fatalf("nonownerappend%d", w.Code)
	}
	actor.EffectiveUser = identity.User{ID: "alice"}
	w := call("POST", base+"/trail", `{"source":"bad","kind":"bad","level":"bad","summary":"own note","detail":{"secret":"value"}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var event activitymodel.TrailEvent
	if e = json.Unmarshal(w.Body.Bytes(), &event); e != nil {
		t.Fatal(e)
	}
	if event.Source != activitymodel.TrailSourceUser || event.Kind != activitymodel.TrailKindNote || event.Level != activitymodel.TrailLevelInfo || event.Summary != "own note" {
		t.Fatalf("fallbacks %+v", event)
	}
	got, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	if got, ok := got.(events.TrailAppended); !ok || got.Event.ID != event.ID {
		t.Fatalf("actualBus %+v", got)
	}
	rows, e := repo.ListTrail(ctx, s.ID, 500)
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	if w = call("POST", base+"/trail", `{`); w.Code != 400 {
		t.Fatal("JSON before owner", w.Code)
	}
	if w = call("POST", base+"/trail", `[]`); w.Code != 422 {
		t.Fatal("source required summary", w.Code)
	}
	if w = call("GET", strings.Replace(base, "ws1", "foreign", 1)+"/trail", ""); w.Code != 403 {
		t.Fatal("workspace role first", w.Code)
	}
	// PUT is deliberately not advertised until the real source proof gate exists.
	if w = call("PUT", base+"/tasks", `{"tasks":[]}`); w.Code != 405 {
		t.Fatal("unsupported PUT", w.Code)
	}
}
