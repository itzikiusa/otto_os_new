package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsessions"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/sshplan"
	"otto/internal/workspaces"
	"testing"
	"time"
)

type fakeDirectPlanner struct {
	request                    orchestrator.OrchestrateRequest
	facts                      orchestrator.Context
	calls                      int
	started, canceled, release chan struct{}
}

func (f *fakeDirectPlanner) Orchestrate(ctx context.Context, request orchestrator.OrchestrateRequest, facts orchestrator.Context) (orchestrator.OrchestrateResponse, error) {
	f.calls++
	f.request = request
	f.facts = facts
	if f.started != nil {
		close(f.started)
		<-ctx.Done()
		close(f.canceled)
		<-f.release
		return orchestrator.OrchestrateResponse{}, ctx.Err()
	}
	return orchestrator.OrchestrateResponse{Plan: orchestrator.ActionPlan{{Kind: orchestrator.Broadcast, Text: request.Text}}}, nil
}
func directFixture(t *testing.T) (*proofHostFixture, *orchestratorHTTPRuntime, *fakeDirectPlanner) {
	t.Helper()
	f := newProofHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	home := t.TempDir()
	manager := sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: home, DataDir: f.dir, Isolated: true})
	t.Cleanup(func() { manager.ShutdownAll(context.Background()) })
	connections, e := connectionsessions.New(context.Background(), f.store, manager, connectionsessions.Options{Terminal: func() sshplan.TerminalOptions { return sshplan.TerminalOptions{Shell: "/never-execute"} }})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(connections.Close)
	fake := &fakeDirectPlanner{}
	owner, e := composeOrchestratorHTTP(context.Background(), f.store, f.tokens, f.policy, manager, providers, connections, fake, BootOptions{Home: func() (string, bool) { return home, true }, Secrets: f.secret})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(owner.Close)
	return f, owner, fake
}
func TestResidualOrchestratorHostUsesSourceContextDTOAndLiteralExecute(t *testing.T) {
	f, owner, fake := directFixture(t)
	ctx := context.Background()
	actor, e := f.tokens.Authenticate(ctx, f.token)
	if e != nil {
		t.Fatal(e)
	}
	if e = settings.New(f.store).Put(ctx, "default_provider", json.RawMessage(`"codex"`)); e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(f.store).Get(ctx, f.workspace)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = workspaces.New(f.store).PatchSettings(ctx, f.workspace, map[string]any{"default_provider": "claude"}); e != nil {
		t.Fatal(e)
	}
	repo := connectionsrepo.New(f.store)
	conn, e := repo.Create(ctx, connectionsrepo.NewConnection{Name: "Global fixture", Kind: connectionsrepo.SSH, Params: json.RawMessage(`{"host":"fixture.invalid"}`), CreatedBy: actor.EffectiveUser.ID})
	if e != nil {
		t.Fatal(e)
	}
	h := dispatchOrchestrator(http.NotFoundHandler(), owner)
	path := "/api/v1/workspaces/" + f.workspace + "/orchestrate"
	w := f.call(h, "POST", path, `{"text":" inspect literal "}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if fake.calls != 1 || fake.request.Optimize || fake.request.AIFallback || fake.request.Text != " inspect literal " || fake.facts.CWD != ws.RootPath || fake.facts.DefaultProvider != "claude" || len(fake.facts.Connections) != 1 || fake.facts.Connections[0].ID != conn.ID || len(fake.facts.AvailableProviders) == 0 {
		t.Fatalf("source request/context %+v %+v", fake.request, fake.facts)
	}
	w = f.call(h, "POST", path+"/execute", `{"plan":[{"action":"broadcast","text":"literal;$(never-shell)"}]}`)
	if w.Code != 200 || w.Body.String() != `{"results":[{"action_index":0,"ok":true,"detail":"broadcast to 0 session(s)","session_ids":[]}]}` {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, bad := range []string{`{"text":null}`, `{"text":"x","text":"y"}`, `{"text":"x","optimize":null}`, `{"text":"x","optimize":5,"later":[`} {
		w = f.call(h, "POST", path, bad)
		if w.Code != 422 {
			t.Fatal(bad, w.Code, w.Body.String())
		}
	}
	before := fake.calls
	w = f.call(h, "POST", path+"/execute", `{"plan":[{"action":"run_command","session_id":"outside","text":"x"}]}`)
	if w.Code != 400 || fake.calls != before {
		t.Fatal("forged plan admitted", w.Code, w.Body.String())
	}
	for _, method := range []string{"GET", "HEAD", "PUT"} {
		w = f.call(h, method, path, "")
		if w.Code != 405 || w.Header().Get("Allow") != "POST" || method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(method, w.Code, w.Body.String())
		}
	}
	for _, tail := range []string{"orchestrate/unknown", "orchestrates", "orchestrate/execute/unknown"} {
		if w = f.call(h, "POST", "/api/v1/workspaces/"+f.workspace+"/"+tail, `{}`); w.Code != 404 {
			t.Fatal(tail, w.Code)
		}
	}
}
func TestResidualOrchestratorPermissionsBeforeExtractionAndNoBorrowedClose(t *testing.T) {
	f, owner, fake := directFixture(t)
	h := dispatchOrchestrator(http.NotFoundHandler(), owner)
	path := "/api/v1/workspaces/" + f.workspace + "/orchestrate"
	if w := call(t, h, "POST", path, "{", "", nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	viewer, e := identity.New(f.store).Create(context.Background(), "orchestrator-viewer", "hash", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec("INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,'viewer')", f.workspace, viewer.ID); e != nil {
		t.Fatal(e)
	}
	if e = f.policy.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	token, e := f.tokens.Issue(context.Background(), viewer.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, method := range []string{"POST", "HEAD", "PUT"} {
		w := call(t, h, method, path, "{", token, nil)
		if w.Code != 403 || method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(method, w.Code, w.Body.String())
		}
	}
	if fake.calls != 0 {
		t.Fatal("denied caller reached planner")
	}
	owner.Close()
	owner.Close()
	if w := f.call(h, "POST", path, `{"text":"x"}`); w.Code != 503 {
		t.Fatal(w.Code)
	}
	if e = f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal(e)
	}
	if owner.manager.LiveCount() != 0 {
		t.Fatal("borrowed manager state changed")
	}
}
func TestResidualOrchestratorSharedCloseCancelsAndJoinsPlanner(t *testing.T) {
	f, owner, fake := directFixture(t)
	fake.started = make(chan struct{})
	fake.canceled = make(chan struct{})
	fake.release = make(chan struct{})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- f.call(dispatchOrchestrator(http.NotFoundHandler(), owner), "POST", "/api/v1/workspaces/"+f.workspace+"/orchestrate", `{"text":"x"}`)
	}()
	select {
	case <-fake.started:
	case <-time.After(3 * time.Second):
		t.Fatal("no accepted planner")
	}
	closed := make(chan struct{})
	go func() { owner.Close(); close(closed) }()
	select {
	case <-fake.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("turn not canceled")
	}
	select {
	case <-closed:
		t.Fatal("owner released before shared planner joined")
	default:
	}
	close(fake.release)
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("owner did not join")
	}
	if w := <-done; w.Code == 200 {
		t.Fatal("canceled planner succeeded")
	}
}
func TestResidualOrchestratorConnectionExecutorRevalidatesFreshVisibilityAndSourceSecret(t *testing.T) {
	f, owner, _ := directFixture(t)
	ctx := context.Background()
	actor, e := f.tokens.Authenticate(ctx, f.token)
	if e != nil {
		t.Fatal(e)
	}
	repo := connectionsrepo.New(f.store)
	ref := "private-test-ref"
	if e = f.secret.Put(ref, "private-material"); e != nil {
		t.Fatal(e)
	}
	conn, e := repo.Create(ctx, connectionsrepo.NewConnection{WorkspaceID: &f.workspace, Name: "SSH", Kind: connectionsrepo.SSH, Params: json.RawMessage(`{"host":"fixture.invalid"}`), SecretRef: &ref, CreatedBy: actor.EffectiveUser.ID})
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	profiles, e := connectionshttp.NewPlanConnections(repo, f.secret, connectionshttp.NewPolicy(f.store), func(_ context.Context, _ auth.Context, c connectionsrepo.Connection, ws string, title, secret *string) (json.RawMessage, error) {
		calls++
		if c.ID != conn.ID || ws != f.workspace || title != nil || secret == nil || *secret != "private-material" {
			t.Fatal(c.ID, ws, title, secret)
		}
		return json.RawMessage(`{"id":"mock-session"}`), nil
	})
	if e != nil {
		t.Fatal(e)
	}
	owner.profiles = profiles
	w := f.call(dispatchOrchestrator(http.NotFoundHandler(), owner), "POST", "/api/v1/workspaces/"+f.workspace+"/orchestrate/execute", `{"plan":[{"action":"open_connection","connection_id":"`+conn.ID+`"}]}`)
	if w.Code != 200 || calls != 1 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	other, e := workspaces.New(f.store).Create(ctx, "Other", t.TempDir(), actor.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	exec := &orchestratorPlanSpawner{owner: owner, actor: actor, workspace: other.ID}
	if _, e = exec.OpenConnection(ctx, conn.ID); e == nil {
		t.Fatal("cross workspace admitted")
	}
	if calls != 1 {
		t.Fatal("cross workspace reached runtime")
	}
}

func TestResidualOrchestratorSourceWorkspaceRoleAndAgentShareGates(t *testing.T) {
	f, owner, fake := directFixture(t)
	ctx := context.Background()
	h := dispatchOrchestrator(http.NotFoundHandler(), owner)
	path := "/api/v1/workspaces/" + f.workspace + "/orchestrate"
	viewer, e := identity.New(f.store).Create(ctx, "planner-role-viewer", "hash", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec("INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,'viewer')", f.workspace, viewer.ID); e != nil {
		t.Fatal(e)
	}
	if e = f.policy.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	token, e := f.tokens.Issue(ctx, viewer.ID)
	if e != nil {
		t.Fatal(e)
	}
	if w := call(t, h, "POST", path, `{"text":"valid"}`, token, nil); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call(t, h, "POST", path, `{"text":null}`, token, nil); w.Code != 422 {
		t.Fatal("source extractor precedes handler workspace role", w.Code, w.Body.String())
	}
	if w := call(t, h, "HEAD", path, "", token, nil); w.Code != 405 || w.Body.Len() != 0 {
		t.Fatal("method fallback does not invoke handler workspace role", w.Code, w.Body.String())
	}
	actor, e := f.tokens.Authenticate(ctx, f.token)
	if e != nil {
		t.Fatal(e)
	}
	actor.Scope = &auth.SessionScope{SessionID: "private-share"}
	request := f.request("POST", path, "{")
	request = request.WithContext(context.WithValue(request.Context(), resolvedFeatureKey{}, actor))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, request)
	if w.Code != 403 {
		t.Fatal("scoped credential reached extraction", w.Code, w.Body.String())
	}
	actor.Scope = nil
	session, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: f.workspace, Kind: sessionmodel.Agent, Provider: "fixture", CWD: t.TempDir(), Title: "Read only", CreatedBy: actor.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	actor.ManagedSessionID = &session.ID
	request = f.request("POST", path, "{")
	request = request.WithContext(context.WithValue(request.Context(), resolvedFeatureKey{}, actor))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, request)
	if w.Code != 403 || fake.calls != 0 {
		t.Fatal("read-only agent reached parser/planner", w.Code, w.Body.String(), fake.calls)
	}
}
