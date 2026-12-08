package swarmhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/channels"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	swruntime "otto/internal/swarm/runtime"
	"otto/internal/swarmrepo"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"otto/internal/workspaces"
)

type httpWorld struct {
	handler              *Handler
	options              Options
	root, viewer, editor identity.User
	tokens               map[string]string
	workspace            workspaces.Workspace
	repo                 *swarmrepo.Repository
}

func httpFixture(t *testing.T) httpWorld {
	t.Helper()
	ctx := context.Background()
	data, home := t.TempDir(), t.TempDir()
	store, e := state.Open(ctx, filepath.Join(data, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	bus, _ := events.NewBus(64)
	t.Cleanup(bus.Close)
	people := identity.New(store)
	root, e := people.Create(ctx, "private-http-root", "fixture", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	viewer, e := people.Create(ctx, "private-http-viewer", "fixture", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	editor, e := people.Create(ctx, "private-http-editor", "fixture", "Editor", false)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(store).Create(ctx, "private-swarm", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, m := range []struct {
		user string
		role workspaces.Role
	}{{viewer.ID, workspaces.Viewer}, {editor.ID, workspaces.Editor}} {
		if e = workspaces.New(store).SetMember(ctx, ws.ID, m.user, m.role); e != nil {
			t.Fatal(e)
		}
	}
	grants := access.NewGrantsRepo(store)
	if e = grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Swarm, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if e = grants.SetGrants(ctx, editor.ID, []access.Grant{{Feature: access.Swarm, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	tokens := auth.New(store)
	issued := map[string]string{}
	for _, u := range []identity.User{root, viewer, editor} {
		issued[u.ID], e = tokens.Issue(ctx, u.ID)
		if e != nil {
			t.Fatal(e)
		}
	}
	absent := filepath.Join(home, "must-never-execute")
	lookup := func(k string) (string, bool) {
		switch k {
		case "HOME", "USERPROFILE":
			return home, true
		case "PATH":
			return "", true
		case "SHELL":
			return absent, true
		}
		return "", false
	}
	overrides := map[string]meta.ProviderOverride{}
	for _, provider := range []string{"claude", "codex", "agy", "shell"} {
		overrides[provider] = meta.ProviderOverride{Cmd: absent, Args: []string{}, ResumeArgs: []string{}}
	}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: lookup, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{Home: home, DataDir: data, Isolated: true, PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		panic("nonprocess Swarm HTTP fixture reached native boundary")
	})})
	t.Cleanup(func() { manager.ShutdownForRestart(context.Background()) })
	turns := agentrun.NewService(manager)
	t.Cleanup(func() { turns.Close(context.Background()) })
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: absent, Home: home, Lifecycle: ctx, Env: [][2]string{{"HOME", home}, {"PATH", ""}}})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close()
	engine := usage.StartEngine(ctx, usage.Config{Enabled: false}, data, usage.EngineOptions{Locate: func(*string) (string, error) { return absent, errors.New("private usage unavailable") }})
	t.Cleanup(func() { engine.Close() })
	budgets, e := budget.New(store, engine)
	if e != nil {
		t.Fatal(e)
	}
	repo := swarmrepo.New(store)
	controls := control.New()
	service, e := swarm.NewService(swarm.ServiceOptions{Store: store, Repository: repo, Control: controls, Home: &home})
	if e != nil {
		t.Fatal(e)
	}
	library := contextengine.NewLibrary(t.TempDir())
	contexts, e := contextengine.New(contextengine.Options{Library: library, ContextRoot: filepath.Join(data, "context"), Env: lookup})
	if e != nil {
		t.Fatal(e)
	}
	secretStore := secrets.NewFileStore(t.TempDir())
	products := productrepo.New(store)
	host, e := swruntime.NewHost(ctx, swruntime.HostOptions{Store: store, Repository: repo, Service: service, Control: controls, Manager: manager, Turns: turns, Events: bus, Providers: registry, Secrets: secretStore, Transports: channels.NewTransports(channels.TransportOptions{}), Orchestrator: orchestrator.NewOrchestrator(runner), Library: library, Contexts: contexts, Products: products, Usage: engine, Budgets: budgets, DataDir: data, Home: home, TempDir: t.TempDir(), LookupEnv: lookup, GitOptions: gitservice.Options{GitBinary: absent, Environment: []string{"PATH=", "HOME=" + home}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(host.Close)
	prod, e := product.NewService(products, issues.NewRepository(store), secretStore)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { prod.Close(context.Background()) })
	policy, e := agentpolicy.New(agentpolicy.Options{Store: store, Events: bus, BootID: "private-swarm-http"})
	if e != nil {
		t.Fatal(e)
	}
	options := Options{Runtime: host, Auth: tokens, Product: prod, RepoReader: &testSwarmRepoReader{store: gitservice.NewStore(store)}, Resolve: func(r *http.Request) (auth.Context, error) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(r.Context(), header[7:])
	}, Guard: func(r *http.Request, a auth.Context, template string) error {
		sid := a.ManagedSessionID
		if sid == nil {
			sid = a.MCPSessionID
		}
		if sid != nil && !agentpolicy.ReadOnlyRouteAllowed(r.Method, template) {
			ro := policy.SessionReadOnly(r.Context(), *sid)
			if ro == nil || *ro {
				return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
			}
		}
		return nil
	}}
	handler, e := New(options)
	if e != nil {
		t.Fatal(e)
	}
	return httpWorld{handler, options, root, viewer, editor, issued, ws, repo}
}
func (w httpWorld) request(t *testing.T, method, path, body string, user identity.User) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if user.ID != "" {
		r.Header.Set("Authorization", "Bearer "+w.tokens[user.ID])
	}
	out := httptest.NewRecorder()
	w.handler.ServeHTTP(out, r)
	return out
}
func decodeResponse[T any](t *testing.T, r *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if r.Code != status {
		t.Fatalf("status=%d want=%d body=%s", r.Code, status, r.Body.String())
	}
	var v T
	if e := json.Unmarshal(r.Body.Bytes(), &v); e != nil {
		t.Fatal(e, r.Body.String())
	}
	return v
}
func TestConcreteSwarmHTTPCRUDSourceAuthoritiesAndImplicitHEAD(t *testing.T) {
	w := httpFixture(t)
	detail := decodeResponse[swarm.SwarmDetail](t, w.request(t, "POST", "/api/v1/workspaces/"+w.workspace.ID+"/swarm/swarms", `{"name":"Private team","config":{"provider":"claude"}}`, w.root), 200)
	sid := detail.Swarm.ID
	if sid == "" || detail.Swarm.CreatedBy != w.root.ID {
		t.Fatal(detail)
	}
	if r := w.request(t, "GET", "/api/v1/swarm/swarms/"+sid, "", w.viewer); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := w.request(t, "HEAD", "/api/v1/swarm/swarms/"+sid, "", w.viewer); r.Code != 403 || r.Body.Len() != 0 {
		t.Fatal("source HEAD requires global Edit", r.Code, r.Body.String())
	}
	denied := w.request(t, "POST", "/api/v1/swarm/swarms/"+sid+"/agents", `{"name":"Editor hire","provider":"codex"}`, w.editor)
	if denied.Code != 403 || !strings.Contains(denied.Body.String(), "creator or a workspace admin") {
		t.Fatal(denied.Code, denied.Body.String())
	}
	hired := decodeResponse[swarmrepo.SwarmAgent](t, w.request(t, "POST", "/api/v1/swarm/swarms/"+sid+"/agents", `{"name":"Editor hire","provider":"claude","soul_name":"catalogue-pick"}`, w.editor), 200)
	if hired.CreatedBy != w.editor.ID {
		t.Fatal(hired)
	}
	project := decodeResponse[swarmrepo.SwarmProject](t, w.request(t, "POST", "/api/v1/swarm/swarms/"+sid+"/projects", `{"name":"Private project"}`, w.editor), 200)
	task := decodeResponse[swarmrepo.SwarmTask](t, w.request(t, "POST", "/api/v1/swarm/projects/"+project.ID+"/tasks", `{"title":"Private task"}`, w.editor), 200)
	if task.CreatedBy != w.editor.ID {
		t.Fatal(task)
	}
	if r := w.request(t, "DELETE", "/api/v1/swarm/tasks/"+task.ID, "", w.editor); r.Code != 204 {
		t.Fatal(r.Code, r.Body.String())
	}
	if _, e := w.repo.GetTask(context.Background(), task.ID); e == nil {
		t.Fatal("actual task row survived deletion")
	}
}
func TestSwarmHTTPGlobalAndCredentialGuardsPrecedeExtraction(t *testing.T) {
	w := httpFixture(t)
	for _, route := range []struct{ method, path string }{{"POST", "/api/v1/workspaces/%FF/swarm/swarms"}, {"PATCH", "/api/v1/swarm/swarms/%FF"}} {
		r := w.request(t, route.method, route.path, `{`, identity.User{})
		if r.Code != 401 {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	if r := w.request(t, "GET", "/api/v1/swarm/presets", "", w.viewer); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	token, _, e := w.options.Auth.IssueMCPTokenWithScope(context.Background(), w.root.ID, nil, auth.MCPScope{})
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("GET", "/api/v1/swarm/presets", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	out := httptest.NewRecorder()
	w.handler.ServeHTTP(out, r)
	if out.Code != 403 || !strings.Contains(out.Body.String(), "mcp-restricted token") {
		t.Fatal(out.Code, out.Body.String())
	}
}

func TestSwarmHTTPGoalsTriggersAndRuntimeControlsUseActualState(t *testing.T) {
	w := httpFixture(t)
	d := decodeResponse[swarm.SwarmDetail](t, w.request(t, "POST", "/api/v1/workspaces/"+w.workspace.ID+"/swarm/swarms", `{"name":"Runtime team"}`, w.root), 200)
	sid := d.ID
	p := decodeResponse[swarmrepo.SwarmProject](t, w.request(t, "POST", "/api/v1/swarm/swarms/"+sid+"/projects", `{"name":"Runtime project"}`, w.root), 200)
	task := decodeResponse[swarmrepo.SwarmTask](t, w.request(t, "POST", "/api/v1/swarm/projects/"+p.ID+"/tasks", `{"title":"Goal owner"}`, w.root), 200)
	goal := decodeResponse[swarmrepo.SwarmGoal](t, w.request(t, "POST", "/api/v1/swarm/tasks/"+task.ID+"/goals", `{"title":"Editor goal","verify_cmd":"fixture verification text","target_value":1000000000000000.1}`, w.editor), 200)
	if goal.CreatedBy != w.editor.ID || goal.MaxRetries != 3 || !goal.Blocking || goal.TargetValue == nil {
		t.Fatal(goal)
	}
	editor, e := w.repo.TaskPromptEditor(context.Background(), task.ID)
	if e != nil || editor == nil || *editor != w.editor.ID {
		t.Fatal(editor, e)
	}
	updated := decodeResponse[swarmrepo.SwarmGoal](t, w.request(t, "PATCH", "/api/v1/swarm/goals/"+goal.ID, `{"metric":null,"verify_cmd":null}`, w.editor), 200)
	if updated.VerifyCmd != nil || updated.Metric != nil {
		t.Fatal(updated)
	}
	trigger := decodeResponse[swarmrepo.SwarmChannelTrigger](t, w.request(t, "POST", "/api/v1/swarm/swarms/"+sid+"/triggers", `{"channel":"custom-source-string","repo_path":"/private-only"}`, w.editor), 200)
	if !trigger.AutoStart || !trigger.Reply || !trigger.Enabled || trigger.CreatedBy != w.editor.ID {
		t.Fatal(trigger)
	}
	trigger = decodeResponse[swarmrepo.SwarmChannelTrigger](t, w.request(t, "PATCH", "/api/v1/swarm/triggers/"+trigger.ID, `{"repo_path":null}`, w.editor), 200)
	if trigger.RepoPath != nil {
		t.Fatal(trigger)
	}
	if r := w.request(t, "POST", "/api/v1/swarm/tasks/"+task.ID+"/verify", "", w.editor); r.Code != 400 || !strings.Contains(r.Body.String(), "resume the swarm") {
		t.Fatal(r.Code, r.Body.String())
	}
	paused := decodeResponse[swarmrepo.Swarm](t, w.request(t, "POST", "/api/v1/workspaces/"+w.workspace.ID+"/swarm/swarms/"+sid+"/pause", "", w.editor), 200)
	if paused.Status != "paused" {
		t.Fatal(paused)
	}
	if r := w.request(t, "DELETE", "/api/v1/swarm/goals/"+goal.ID, "", w.editor); r.Code != 200 || r.Body.String() != "{}" {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := w.request(t, "DELETE", "/api/v1/swarm/triggers/"+trigger.ID, "", w.editor); r.Code != 200 || r.Body.String() != "{}" {
		t.Fatal(r.Code, r.Body.String())
	}
}

type testSwarmRepoReader struct {
	store *gitservice.Store
}

func (r *testSwarmRepoReader) UsesStore(s *state.Store) bool { return r.store.UsesStore(s) }

func (r *testSwarmRepoReader) ListWorkspaceRepos(ctx context.Context, workspaceID string) ([]RepoSummary, error) {
	rows, err := r.store.ListRepos(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]RepoSummary, len(rows))
	for i := range rows {
		out[i] = RepoSummary{ID: rows[i].ID, Name: rows[i].Name, Path: rows[i].Path}
	}
	return out, nil
}
