package sessionshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/activityrepo"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type fixture struct {
	registry *meta.Registry
	activity *activityrepo.Repo
	store    *state.Store
	manager  *sessionmanager.Manager
	repo     *sessionsrepo.Repo
	ws       workspaces.Workspace
	users    map[string]identity.User
	handler  http.Handler
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	dir, home, work := t.TempDir(), t.TempDir(), t.TempDir()
	store, e := state.Open(ctx, filepath.Join(dir, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	f := &fixture{store: store, repo: sessionsrepo.New(store), users: map[string]identity.User{}}
	users := identity.New(store)
	for _, name := range []string{"root", "owner", "other", "viewer", "outsider"} {
		u, e := users.Create(ctx, name, "fixture-only", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		f.users[name] = u
		if e = access.NewGrantsRepo(store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	wr := workspaces.New(store)
	f.ws, e = wr.Create(ctx, "Session HTTP fixture", work, f.users["owner"].ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"other", "viewer"} {
		role := workspaces.Editor
		if name == "viewer" {
			role = workspaces.Viewer
		}
		if e = wr.SetMember(ctx, f.ws.ID, f.users[name].ID, role); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = wr.EnsureScratch(ctx, home); e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(256)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		if k == "SHELL" {
			return "/bin/sh", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	f.registry = registry
	f.activity = activityrepo.New(store)
	f.manager = sessionmanager.New(f.repo, bus, registry, sessionmanager.Options{DataDir: dir, Home: home, Isolated: true, Activity: f.activity})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, e := f.manager.ShutdownAll(ctx); e != nil {
			t.Error(e)
		}
	})
	f.handler, e = New(Options{Events: bus, Shutdown: context.Background(), Manager: f.manager, Sessions: f.repo, Workspaces: wr, Resolve: func(r *http.Request) (auth.Context, error) {
		u := f.users[r.Header.Get("X-Fixture-User")]
		a := auth.Context{RealUser: u, EffectiveUser: u}
		if sid := r.Header.Get("X-Fixture-Agent"); sid != "" {
			a.ManagedSessionID = &sid
		}
		if r.Header.Get("X-Fixture-MCP") == "yes" {
			a.MCPOnly = true
		}
		if sid := r.Header.Get("X-Fixture-Share"); sid != "" {
			a.Scope = &auth.SessionScope{SessionID: sid, Role: auth.Role(r.Header.Get("X-Fixture-Role")), OTPPending: r.Header.Get("X-Fixture-Pending") == "yes"}
		}
		return a, nil
	}, Policy: NewPolicy(store, func(*http.Request, auth.Context, string) error { return nil })})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *fixture) call(t *testing.T, user, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-Fixture-User", user)
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}
func expect(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status=%d wanted=%d body=%s", w.Code, status, w.Body.String())
	}
}
func (f *fixture) shell(t *testing.T, creator, script string) sessionmodel.Session {
	t.Helper()
	p := "fixture-shell"
	s, e := f.manager.Create(context.Background(), f.ws, f.users[creator].ID, sessionmanager.CreateRequest{Kind: sessionmodel.Connection, Provider: &p, Meta: json.RawMessage(`{}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", script}, CWD: &f.ws.RootPath, Env: [][2]string{{"HOME", f.ws.RootPath}}})
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func rows(t *testing.T, w *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	expect(t, w, 200)
	var v []map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestRealConnectionShellInputScreenKillAndOfflineRead(t *testing.T) {
	f := setup(t)
	s := f.shell(t, "owner", "printf 'HTTP_READY\\n'; IFS= read -r line; printf 'HTTP_GOT:%s\\n' \"$line\"; sleep 20")
	path := "/api/v1/sessions/" + s.ID
	expect(t, f.call(t, "owner", "POST", path+"/input", `{"text":"sent-by-http"}`), 200)
	deadline := time.Now().Add(5 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		w := f.call(t, "owner", "GET", path+"/screen", "")
		expect(t, w, 200)
		var v struct {
			Live  bool
			Lines []string
		}
		_ = json.Unmarshal(w.Body.Bytes(), &v)
		for _, line := range v.Lines {
			if line == "HTTP_GOT:sent-by-http" {
				found = true
			}
		}
		if found {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !found {
		t.Fatal("HTTP input never executed by actual shell")
	}
	expect(t, f.call(t, "other", "GET", path, ""), 403)
	expect(t, f.call(t, "viewer", "GET", path+"/screen", ""), 403)
	expect(t, f.call(t, "outsider", "POST", path+"/input", `{"text":"denied"}`), 403)
	expect(t, f.call(t, "owner", "POST", path+"/kill", ""), 200)
	if f.manager.IsLive(s.ID) {
		t.Fatal("kill did not retire live PTY")
	}
	w := f.call(t, "owner", "GET", path+"/screen", "")
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"live":false`) {
		t.Fatal(w.Body.String())
	}
	if f.manager.IsLive(s.ID) {
		t.Fatal("screen unexpectedly resumed")
	}
	expect(t, f.call(t, "owner", "POST", path+"/resume", ""), 409)
	expect(t, f.call(t, "root", "HEAD", path, ""), 200)
	if w = f.call(t, "root", "HEAD", path+"/screen", ""); w.Body.Len() != 0 {
		t.Fatal("HEAD emitted response body")
	}
}
func TestListScopesDefaultsIDsAndQueryValidationOrder(t *testing.T) {
	f := setup(t)
	a := f.shell(t, "owner", "sleep 20")
	b := f.shell(t, "other", "sleep 20")
	path := "/api/v1/workspaces/" + f.ws.ID + "/sessions"
	if got := rows(t, f.call(t, "owner", "GET", path, "")); len(got) != 2 {
		t.Fatalf("ws creator admin rows=%v", got)
	}
	got := rows(t, f.call(t, "other", "GET", path, ""))
	if len(got) != 1 || got[0]["id"] != b.ID {
		t.Fatalf("editor scoped rows=%v", got)
	}
	if got := rows(t, f.call(t, "viewer", "GET", path, "")); len(got) != 0 {
		t.Fatalf("viewer rows=%v", got)
	}
	expect(t, f.call(t, "outsider", "GET", path, ""), 403)
	expect(t, f.call(t, "outsider", "GET", path+"?archived=TRUE", ""), 400)
	expect(t, f.call(t, "root", "GET", path+"?kind=bogus&before=no-date&ids="+strings.Repeat("x,", 65), ""), 200)
	expect(t, f.call(t, "root", "GET", path+"?before=no-date", ""), 400)
	expect(t, f.call(t, "root", "GET", path+"?limit=4294967296", ""), 400)
	expect(t, f.call(t, "root", "GET", path+"?archived=true&archived=false", ""), 400)
	if got := rows(t, f.call(t, "root", "GET", "/api/v1/sessions?ids=", "")); len(got) != 0 {
		t.Fatal(got)
	}
	expect(t, f.call(t, "owner", "POST", "/api/v1/sessions/"+a.ID+"/archive", ""), 200)
	if got := rows(t, f.call(t, "root", "GET", "/api/v1/sessions", "")); len(got) != 1 {
		t.Fatalf("global archived default=%v", got)
	}
	if got := rows(t, f.call(t, "root", "GET", "/api/v1/sessions?ids="+a.ID, "")); len(got) != 1 {
		t.Fatalf("archived fetch id=%v", got)
	}
}
func TestExtractionCreationAndAgentShareBoundaries(t *testing.T) {
	f := setup(t)
	s := f.shell(t, "owner", "sleep 20")
	path := "/api/v1/sessions/" + s.ID
	create := "/api/v1/workspaces/" + f.ws.ID + "/sessions"
	expect(t, f.call(t, "viewer", "POST", create, `{"kind":false}`), 400)
	expect(t, f.call(t, "owner", "POST", create, `{"kind":"connection","provider":"fixture-shell"}`), 400)
	expect(t, f.call(t, "owner", "POST", create, `{"kind":"connection","kind":"agent"}`), 422)
	expect(t, f.call(t, "owner", "POST", path+"/input", `{"text":"x","submit":false}`, "X-Fixture-Agent", "unrelated"), 403)
	expect(t, f.call(t, "owner", "POST", path+"/kill", "", "X-Fixture-Agent", "unrelated"), 403)
	expect(t, f.call(t, "root", "POST", "/api/v1/app/kill-sessions", "", "X-Fixture-Agent", s.ID), 403)
	expect(t, f.call(t, "owner", "GET", path, "", "X-Fixture-MCP", "yes"), 403)
	expect(t, f.call(t, "owner", "GET", path, "", "X-Fixture-Share", s.ID, "X-Fixture-Role", "viewer"), 200)
	expect(t, f.call(t, "owner", "HEAD", path, "", "X-Fixture-Share", s.ID, "X-Fixture-Role", "viewer"), 403)
	expect(t, f.call(t, "owner", "POST", path+"/input", `{"text":"x"}`, "X-Fixture-Share", s.ID, "X-Fixture-Role", "viewer"), 403)
	expect(t, f.call(t, "owner", "GET", path, "", "X-Fixture-Share", s.ID, "X-Fixture-Role", "editor", "X-Fixture-Pending", "yes"), 403)
	expect(t, f.call(t, "owner", "GET", path+"/screen", "", "X-Fixture-Share", s.ID, "X-Fixture-Role", "editor"), 403)
	for _, suffix := range []string{"resize", "shutdown", "reconnect"} {
		expect(t, f.call(t, "root", "POST", path+"/"+suffix, `{}`), 404)
	}
}

func TestMetadataProtectionBulkOutcomesAndNonObjectPatch(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	s := f.shell(t, "other", "sleep 20")
	path := "/api/v1/sessions/" + s.ID
	if e := f.repo.MergeMeta(ctx, s.ID, json.RawMessage(`{"read_only":true,"swarm_id":"original","mcp_profiles":["a"],"custom":{"a":1,"b":2}}`)); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "other", "PATCH", path, `{"meta":{"swarm_id":"changed","mcp_profiles":1}}`), 403)
	expect(t, f.call(t, "other", "PATCH", path, `{"meta":{"read_only":false}}`), 403)
	expect(t, f.call(t, "other", "PATCH", path, `{"meta":{"mcp_profiles":[null]}}`), 400)
	expect(t, f.call(t, "other", "PATCH", path, `{"meta":{"mcp_profiles":["b"]}}`, "X-Fixture-Agent", s.ID), 403)
	expect(t, f.call(t, "other", "PATCH", path, `{"title":"renamed","meta":{"read_only":true,"swarm_id":"original","mcp_profiles":["a"],"custom":{"c":3}}}`), 200)
	stored, e := f.manager.Get(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	var m map[string]any
	_ = json.Unmarshal(stored.Meta, &m)
	if m["read_only"] != true || m["swarm_id"] != "original" || stored.Title != "renamed" {
		t.Fatalf("protected roundtrip=%s", stored.Meta)
	}
	if custom := m["custom"].(map[string]any); len(custom) != 1 || custom["c"] != float64(3) {
		t.Fatalf("nested replace=%v", custom)
	}
	expect(t, f.call(t, "other", "PATCH", path, `{"title":"persists-first","meta":{"account_label":"forbidden-by-manager"}}`), 400)
	stored, e = f.manager.Get(ctx, s.ID)
	if e != nil || stored.Title != "persists-first" {
		t.Fatalf("partial title=%v %v", stored, e)
	}
	expect(t, f.call(t, "other", "PATCH", path, `{"meta":[1,2]}`), 200)
	own := f.shell(t, "owner", "sleep 20")
	ids, _ := json.Marshal([]string{own.ID, s.ID, "missing", own.ID})
	w := f.call(t, "other", "POST", "/api/v1/sessions/bulk", `{"action":"kill","ids":`+string(ids)+`}`)
	expect(t, w, 200)
	var result []struct {
		ID    string
		OK    bool
		Error *string
	}
	if e = json.Unmarshal(w.Body.Bytes(), &result); e != nil {
		t.Fatal(e)
	}
	if len(result) != 4 || result[0].OK || !result[1].OK || result[2].OK || result[3].OK || result[0].Error == nil || *result[0].Error != "forbidden: forbidden" {
		t.Fatalf("bulk=%s", w.Body.String())
	}
	expect(t, f.call(t, "root", "POST", "/api/v1/sessions/bulk", `{"action":"unsupported","ids":[]}`), 400)
	expect(t, f.call(t, "root", "DELETE", path, ""), 204)
	expect(t, f.call(t, "root", "GET", path, ""), 404)
}

func TestWaitUsesActualStatusEventsAndValidatesAfterOwnership(t *testing.T) {
	f := setup(t)
	s := f.shell(t, "other", "sleep 20")
	path := "/api/v1/sessions/" + s.ID + "/wait"
	expect(t, f.call(t, "owner", "GET", path+"?status=running&timeout_secs=0", ""), 200)
	expect(t, f.call(t, "other", "GET", path+"?status=,,&timeout_secs=0", ""), 400)
	expect(t, f.call(t, "outsider", "GET", path+"?status=,,&timeout_secs=0", ""), 403)
	expect(t, f.call(t, "root", "GET", path+"?timeout_secs=-1", ""), 400)
	w := f.call(t, "other", "GET", path+"?status=IDLE,ExItEd&timeout_secs=0", "")
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"reached":false`) {
		t.Fatal(w.Body.String())
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.call(t, "other", "GET", path+"?status=exited&timeout_secs=2", "") }()
	time.Sleep(40 * time.Millisecond)
	if e := f.manager.KillSession(context.Background(), s.ID); e != nil {
		t.Fatal(e)
	}
	select {
	case w := <-done:
		expect(t, w, 200)
		if !strings.Contains(w.Body.String(), `"reached":true`) {
			t.Fatal(w.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("real manager status event did not wake waiter")
	}
}

func TestSourceHEADFeatureTierAndEnforcedBoundPageMapping(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	s := f.shell(t, "other", "sleep 20")
	path := "/api/v1/sessions/" + s.ID
	grants := access.NewGrantsRepo(f.store)
	if e := grants.SetGrants(ctx, f.users["other"].ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "other", "GET", path, ""), 200)
	// policy_for's source `get` is exact GET; generated HEAD on these two
	// conditional arms is Edit. Explicit screen/wait/global arms remain View.
	expect(t, f.call(t, "other", "HEAD", path, ""), 403)
	expect(t, f.call(t, "other", "HEAD", "/api/v1/workspaces/"+f.ws.ID+"/sessions", ""), 403)
	expect(t, f.call(t, "other", "HEAD", "/api/v1/sessions", ""), 200)
	expect(t, f.call(t, "other", "HEAD", path+"/screen", ""), 200)
	conn, e := connectionsrepo.New(f.store).Create(ctx, connectionsrepo.NewConnection{Name: "bound fixture", Kind: connectionsrepo.Mysql, Params: json.RawMessage(`{}`), CreatedBy: f.users["other"].ID, WorkspaceID: &f.ws.ID})
	if e != nil {
		t.Fatal(e)
	}
	provider := "fixture-shell"
	bound, e := f.manager.Create(ctx, f.ws, f.users["other"].ID, sessionmanager.CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, ConnectionID: &conn.ID, Meta: json.RawMessage(`{}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "sleep 20"}, CWD: &f.ws.RootPath})
	if e != nil {
		t.Fatal(e)
	}
	policies := access.NewResourceAccessRepo(f.store)
	current, e := policies.GetPolicy(ctx, access.Connection, conn.ID)
	if e != nil {
		t.Fatal(e)
	}
	policy := access.AccessPolicy{Kind: access.Connection, ResourceID: conn.ID, Mode: access.Enforced, Rules: []access.AccessRule{{ID: "session-shell", SubjectKind: access.SubjectUser, SubjectID: f.users["other"].ID, Effect: access.Allow, Operations: []string{"discover", "shell"}}}}
	current, e = policies.PutPolicy(ctx, policy, current.Revision, access.AccessActor{RealUserID: f.users["root"].ID})
	if e != nil {
		t.Fatal(e)
	}
	if e = grants.SetGrants(ctx, f.users["other"].ID, []access.Grant{{Feature: access.Connections, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	boundPath := "/api/v1/sessions/" + bound.ID
	expect(t, f.call(t, "other", "GET", boundPath, ""), 200)
	expect(t, f.call(t, "other", "POST", boundPath+"/input", `{"text":"","submit":false}`), 200)
	expect(t, f.call(t, "other", "GET", boundPath+"/screen", ""), 403)
	expect(t, f.call(t, "other", "POST", boundPath+"/resume", ""), 403)
	expect(t, f.call(t, "other", "POST", boundPath+"/kill", ""), 200)
	if e = grants.SetGrants(ctx, f.users["other"].ID, []access.Grant{{Feature: access.Connections, Capability: access.View}, {Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	policy.Rules = nil
	if _, e = policies.PutPolicy(ctx, policy, current.Revision, access.AccessActor{RealUserID: f.users["root"].ID}); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "other", "GET", boundPath, ""), 403)
	got := rows(t, f.call(t, "other", "GET", "/api/v1/sessions", ""))
	if len(got) != 1 || got[0]["id"] != s.ID {
		t.Fatalf("revoked bound row leaked=%v", got)
	}
}

func TestActualShellAgentCreationMetadataAndExtractorCaps(t *testing.T) {
	f := setup(t)
	create := "/api/v1/workspaces/" + f.ws.ID + "/sessions"
	w := f.call(t, "owner", "POST", create, `{"kind":"agent","provider":"shell","title":"HTTP shell","meta":{"delegated_by":"forged","ui_control":{"enabled":true}}}`)
	expect(t, w, 200)
	var s sessionmodel.Session
	if e := json.Unmarshal(w.Body.Bytes(), &s); e != nil {
		t.Fatal(e)
	}
	if !f.manager.IsLive(s.ID) || s.Provider != "shell" {
		t.Fatalf("actual shell notlive=%s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"live"`) {
		t.Fatal("create exposed transient list annotation")
	}
	var m map[string]any
	_ = json.Unmarshal(s.Meta, &m)
	if _, ok := m["delegated_by"]; ok {
		t.Fatal("human forged delegation survived")
	}
	if _, ok := m["ui_control"]; ok {
		t.Fatal("create forged UI control survived")
	}
	if work, ok := m["work"].(map[string]any); !ok || work["origin"] != "manual" {
		t.Fatalf("manual work ref=%v", m)
	}
	w = f.call(t, "owner", "POST", create, `{"kind":{"agent":null},"provider":"shell","meta":{"work":{"origin":"caller"},"delegated_by":"forged"}}`, "X-Fixture-Agent", s.ID)
	expect(t, w, 200)
	var child sessionmodel.Session
	if e := json.Unmarshal(w.Body.Bytes(), &child); e != nil {
		t.Fatal(e)
	}
	_ = json.Unmarshal(child.Meta, &m)
	if m["delegated_by"] != s.ID || m["work"].(map[string]any)["origin"] != "caller" {
		t.Fatalf("worker metadata=%s", child.Meta)
	}
	expect(t, f.call(t, "owner", "POST", "/api/v1/sessions/"+child.ID+"/input", `{"text":"printf blocked"}`, "X-Fixture-Agent", s.ID), 403)
	expect(t, f.call(t, "owner", "POST", "/api/v1/sessions/"+child.ID+"/kill", "", "X-Fixture-Agent", s.ID), 200)
	expect(t, f.call(t, "viewer", "POST", create, `{"kind":"agent","provider":123}`), 422)
	expect(t, f.call(t, "root", "POST", create, `{"kind":"agent","provider":"shell","meta":"`+strings.Repeat("x", 2*1024*1024)+`"}`), 413)
	expect(t, f.call(t, "root", "POST", create, `{}`, "Content-Type", "text/plain"), 415)
	expect(t, f.call(t, "root", "POST", "/api/v1/sessions/bulk", `{"action":"kill","ids":[null]}`), 422)
	expect(t, f.call(t, "root", "POST", create, `{"kind":false}`), 400)
	expect(t, f.call(t, "root", "POST", create, `{"kind":"connection"}`), 400)
	expect(t, f.call(t, "owner", "POST", "/api/v1/app/kill-sessions", ""), 403)
	expect(t, f.call(t, "root", "POST", "/api/v1/app/kill-sessions", ""), 200)
	if f.manager.LiveCount() != 0 {
		t.Fatal("killall did not stop actual private shells")
	}
}

func TestScopedWriteCarriesSourceWithheldRootCredential(t *testing.T) {
	f := setup(t)
	s := f.shell(t, "root", "sleep 20")
	r := httptest.NewRequest("POST", "/api/v1/sessions/"+s.ID+"/input", strings.NewReader(`{"text":"","submit":false}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Fixture-User", "root")
	r.Header.Set("X-Fixture-Share", s.ID)
	r.Header.Set("X-Fixture-Role", "editor")
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	expect(t, w, 200)
	c := auth.RequestCredentialFrom(r.Context())
	if !c.Agent || !c.RootWithheld {
		t.Fatalf("scoped credential=%+v", c)
	}
}

func TestSourceJSONWireDoesNotEscapeHTML(t *testing.T) {
	f := setup(t)
	s := f.shell(t, "other", "sleep 20")
	w := f.call(t, "other", "PATCH", "/api/v1/sessions/"+s.ID, `{"title":"<Otto>&"}`)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"title":"<Otto>&"`) {
		t.Fatalf("JSON wire drift=%s", w.Body.String())
	}
}
