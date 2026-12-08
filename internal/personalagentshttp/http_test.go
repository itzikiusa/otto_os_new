package personalagentshttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/agentrun"
	"otto/internal/assistantdocs"
	"otto/internal/auth"
	"otto/internal/automation"
	"otto/internal/channels"
	"otto/internal/chronotime"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/meta"
	"otto/internal/notifications"
	"otto/internal/orchestrator"
	"otto/internal/personalagents"
	"otto/internal/personalagentsrepo"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type httpFixture struct {
	h                 *Handler
	engine            *personalagents.Engine
	store             *state.Store
	agent             personalagentsrepo.PersonalAgent
	pool              *personalagents.RunPool
	manager           *sessionmanager.Manager
	policy            *agentpolicy.Service
	bus               *events.Bus
	data, home, token string
	user              identity.User
	workspace         workspaces.Workspace
}

func httpFixtureNew(t *testing.T) *httpFixture {
	t.Helper()
	ctx := context.Background()
	data, home := t.TempDir(), t.TempDir()
	t.Logf("private fixture test_pid=%d started_utc=%s HOME=%q DataDir=%q", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano), home, data)
	store, e := state.Open(ctx, filepath.Join(data, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	user, e := identity.New(store).Create(ctx, "private-agent-engine", "unused-private-hash", "Engine", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(store).Create(ctx, "Engine fixture", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	bus, _ := events.NewBus(128)
	t.Cleanup(bus.Close)
	// Every native command is absent and absolute. The final pre-spawn fence
	// fails this private nonprocess fixture before sandbox/git/PTY effects if
	// a held-admission test ever regresses.
	forbiddenProgram := filepath.Join(data, "never-execute-provider")
	overrides := map[string]meta.ProviderOverride{}
	for _, name := range []string{"claude", "codex", "agy", "shell"} {
		overrides[name] = meta.ProviderOverride{Cmd: forbiddenProgram, Args: []string{}, ResumeArgs: []string{}}
	}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: func(key string) (string, bool) {
		if key == "HOME" || key == "USERPROFILE" {
			return home, true
		}
		if key == "SHELL" {
			return forbiddenProgram, true
		}
		if key == "PATH" {
			return "", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool {
		// Source shell fallback also names the absent private SHELL above;
		// it cannot choose an installed login shell or resolve a provider.
		return false
	}})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{DataDir: data, Home: home, Isolated: true, IngestBase: "http://127.0.0.1:0",
		PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
			panic("nonprocess fixture reached native creation boundary")
		}),
	})
	t.Cleanup(func() { _, _ = manager.ShutdownAll(context.Background()) })
	turns := agentrun.NewService(manager)
	t.Cleanup(func() { turns.Close(context.Background()) })
	contexts, e := contextengine.New(contextengine.Options{Library: contextengine.NewLibrary(t.TempDir()), ContextRoot: filepath.Join(home, "context"), Env: func(string) (string, bool) { return "", false }})
	if e != nil {
		t.Fatal(e)
	}
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "must-never-execute"), Home: home, Env: [][2]string{{"HOME", home}, {"PATH", ""}}, Lifecycle: ctx, Roots: transcript.TranscriptRoots{}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runner.Close)
	delivery, e := reportdelivery.New(ctx, reportdelivery.Options{Store: store, Secrets: secrets.NewFileStore(t.TempDir()), Transports: channels.NewTransports(channels.TransportOptions{})})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(delivery.Close)
	noticesRepo, e := notifications.New(store)
	if e != nil {
		t.Fatal(e)
	}
	noticesService, e := notifications.NewService(noticesRepo, bus)
	if e != nil {
		t.Fatal(e)
	}
	notices, e := automation.NewRunNotices(ctx, automation.RunNoticeOptions{Store: store, Notifications: noticesService, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(notices.Close)
	pool := personalagents.NewRunPool(1)
	policy, e := agentpolicy.New(agentpolicy.Options{Store: store, Events: bus, BootID: "private-personal-agent"})
	if e != nil {
		t.Fatal(e)
	}
	engine, e := personalagents.NewEngine(ctx, personalagents.EngineOptions{Store: store, Manager: manager, Turns: turns, Contexts: contexts, Orchestrator: orchestrator.NewOrchestrator(runner), Delivery: delivery, Notices: notices, Policy: policy, Events: bus, DataDir: data, Home: home, LookupEnv: func(string) (string, bool) { return "", false }, Pool: pool})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if e := engine.Close(c); e != nil {
			t.Error(e)
		}
	})
	repo := personalagentsrepo.New(store)
	in := personalagentsrepo.NewPersonalAgentDefaults(ws.ID, "Private engine")
	in.CreatedBy = &user.ID
	agent, e := repo.Create(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	tokens := auth.New(store)
	token, _, e := tokens.IssueAPIToken(ctx, user.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	h, e := New(Options{Agents: repo, Rooms: personalagentsrepo.NewRooms(store), Engine: engine, Manager: manager, AgentPolicy: policy, Events: bus, DataDir: data, Home: home, BootID: "private-personal-agent", Policy: NewPolicy(store, policy), Resolve: func(r *http.Request) (auth.Context, error) {
		return tokens.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}})
	if e != nil {
		t.Fatal(e)
	}
	return &httpFixture{h: h, engine: engine, store: store, agent: agent, pool: pool, manager: manager, policy: policy, bus: bus, data: data, home: home, user: user, workspace: ws, token: token}
}
func (f *httpFixture) call(t *testing.T, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func expect(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status%d want%d body%s", w.Code, status, w.Body.String())
	}
}
func (f *httpFixture) member(t *testing.T, name string, role workspaces.Role) (identity.User, string) {
	t.Helper()
	u, e := identity.New(f.store).Create(context.Background(), name, "unused", "Member", false)
	if e != nil {
		t.Fatal(e)
	}
	if e := workspaces.New(f.store).SetMember(context.Background(), f.workspace.ID, u.ID, role); e != nil {
		t.Fatal(e)
	}
	if e := access.NewGrantsRepo(f.store).SetGrants(context.Background(), u.ID, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	token, _, e := auth.New(f.store).IssueAPIToken(context.Background(), u.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	return u, token
}
func TestHTTPActualRowsRolesExtractionAndSourceOwnerAdoption(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	base := "/api/v1/personal-agents/" + f.agent.ID
	expect(t, f.call(t, "GET", base, "", ""), 401)
	editor, token := f.member(t, "private-editor", workspaces.Editor)
	expect(t, f.call(t, "PATCH", base, `{"name":"renamed"}`, token), 200)
	expect(t, f.call(t, "PATCH", base, `{"soul_md":"other user instructions"}`, token), 403)
	_, viewer := f.member(t, "private-viewer", workspaces.Viewer)
	expect(t, f.call(t, "PATCH", base, `{`, viewer), 400)
	expect(t, f.call(t, "PATCH", base, `{"name":"no"}`, viewer), 403)
	in := personalagentsrepo.NewPersonalAgentDefaults(f.workspace.ID, "ownerless")
	a, e := personalagentsrepo.New(f.store).Create(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "PATCH", "/api/v1/personal-agents/"+a.ID, `{"provider":"bad provider!"}`, token), 400)
	adopted, e := personalagentsrepo.New(f.store).Get(ctx, a.ID)
	if e != nil || adopted.CreatedBy == nil || *adopted.CreatedBy != editor.ID {
		t.Fatal("source adoption precedes later validation", adopted, e)
	}
	expect(t, f.call(t, "GET", base+"/run", "", f.token), 405)
	expect(t, f.call(t, "GET", base+"/unknown", "", f.token), 404)
	w := f.call(t, "HEAD", base, "", f.token)
	expect(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD representation", w.Body.String(), w.Header())
	}
}
func TestHTTPViewerSeedPresetsOnceAndActualMarker(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	if e := personalagentsrepo.New(f.store).Delete(ctx, f.agent.ID); e != nil {
		t.Fatal(e)
	}
	_, token := f.member(t, "seed-viewer", workspaces.Viewer)
	path := "/api/v1/workspaces/" + f.workspace.ID + "/personal-agents"
	w := f.call(t, "GET", path, "", token)
	expect(t, w, 200)
	var rows []personalagentsrepo.PersonalAgent
	if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 4 {
		t.Fatal(string(w.Body.Bytes()), e)
	}
	for _, a := range rows {
		if a.CreatedBy != nil || a.Enabled {
			t.Fatal("source safe presets", a)
		}
		if e := personalagentsrepo.New(f.store).Delete(ctx, a.ID); e != nil {
			t.Fatal(e)
		}
	}
	w = f.call(t, "GET", path, "", token)
	expect(t, w, 200)
	if w.Body.String() != "[]" {
		t.Fatal("deleted presets resurrected", w.Body.String())
	}
}

func TestHTTPSourceRouteCatalogMethodsAndAllAuthFloors(t *testing.T) {
	f := httpFixtureNew(t)
	raw, e := os.ReadFile("testdata/routes.json")
	if e != nil {
		t.Fatal(e)
	}
	var declared []struct{ Method, Path string }
	if e = json.Unmarshal(raw, &declared); e != nil {
		t.Fatal(e)
	}
	if len(declared) != 36 || len(routes) != 36 {
		t.Fatal("source binding inventory changed", len(declared), len(routes))
	}
	actual := map[string]bool{}
	for _, rt := range routes {
		actual[rt.method+" "+rt.template] = true
	}
	for _, rt := range declared {
		if !actual[rt.Method+" "+rt.Path] {
			t.Fatal("missing exact source binding", rt)
		}
		path := rt.Path
		for _, key := range []string{"id", "schedule_id", "run_id", "goal_id", "agent_id"} {
			path = strings.ReplaceAll(path, "{"+key+"}", "fixture-"+key)
		}
		if !HandlesHTTP(path) {
			t.Fatal("source path missed", path)
		}
		w := f.call(t, rt.Method, path, `{}`, "")
		expect(t, w, 401)
		if rt.Method == "GET" {
			w = f.call(t, "HEAD", path, "", "")
			expect(t, w, 401)
			if w.Body.Len() != 0 {
				t.Fatal("HEAD unauthorized body", path, w.Body.String())
			}
		}
		expect(t, f.call(t, "TRACE", path, "", f.token), 405)
	}
	for _, path := range []string{"/api/v1/personal-agents/", "/api/v1/personal-agents/a/unread", "/api/v1/agent-rooms/a/members/", "/api/v1/personal-agents/a/goals/g/run/"} {
		if HandlesHTTP(path) {
			t.Fatal("invented alias", path)
		}
	}
}

func responseObject(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &m); e != nil {
		t.Fatal(w.Body.String(), e)
	}
	return m
}
func jsonBody(v any) string { raw, _ := json.Marshal(v); return string(raw) }
func (f *httpFixture) session(t *testing.T, agent personalagentsrepo.PersonalAgent, creator string, readOnly bool) (string, string) {
	t.Helper()
	s, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: agent.WorkspaceID, Kind: sessionmodel.Agent, Provider: "claude", Title: "private persisted session", CWD: f.workspace.RootPath, CreatedBy: creator, Meta: json.RawMessage(jsonBody(map[string]any{"personal_agent": agent.ID, "read_only": readOnly, "personal_agent_chat": true}))})
	if e != nil {
		t.Fatal(e)
	}
	token, _, e := auth.New(f.store).IssueSessionAPIToken(context.Background(), creator, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	return s.ID, token
}
func TestHTTPSourceHEADFeatureExceptionsAndCredentialFloors(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	u, token := f.member(t, "view-feature", workspaces.Viewer)
	if e := access.NewGrantsRepo(f.store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/personal-agents/" + f.agent.ID
	expect(t, f.call(t, "GET", base, "", token), 200)
	expect(t, f.call(t, "HEAD", base, "", token), 403)
	expect(t, f.call(t, "HEAD", base+"/runs", "", token), 200)
	run, e := f.h.o.Agents.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: f.agent.ID, WorkspaceID: f.workspace.ID, Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "HEAD", "/api/v1/personal-agents/runs/"+run.ID+"/report", "", token), 404)
	sid, readonly := f.session(t, f.agent, f.user.ID, true)
	expect(t, f.call(t, "GET", base, "", readonly), 200)
	for _, path := range []string{base, base + "/autonomy", base + "/run"} {
		method := "POST"
		if path == base {
			method = "PATCH"
		}
		if strings.HasSuffix(path, "autonomy") {
			method = "PUT"
		}
		w := f.call(t, method, path, `{`, readonly)
		expect(t, w, 403)
		if !strings.Contains(w.Body.String(), "read-only") {
			t.Fatal(w.Body.String())
		}
	}
	mcp, e := auth.New(f.store).IssueMCPToken(ctx, f.user.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	w := f.call(t, "GET", base, "", mcp)
	expect(t, w, 403)
	if !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Body.String())
	}
	share, _, e := auth.New(f.store).IssueShareToken(ctx, f.user.ID, sid, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	w = f.call(t, "GET", base, "", share)
	expect(t, w, 403)
	if !strings.Contains(w.Body.String(), "scoped to a single session") {
		t.Fatal(w.Body.String())
	}
}
func TestHTTPRealSchedulesCadenceIdempotencyOwnershipAndRearm(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	base := "/api/v1/personal-agents/" + f.agent.ID + "/schedules"
	_, editor := f.member(t, "schedule-editor", workspaces.Editor)
	expect(t, f.call(t, "POST", base, `{"schedule":{"cadence":"interval","every_min":15},"directive":"different owner prompt"}`, editor), 403)
	body := `{"idempotency_key":"same-key","schedule":{"cadence":"interval","every_min":15}}`
	w := f.call(t, "POST", base, body, editor)
	expect(t, w, 200)
	id := responseObject(t, w)["id"].(string)
	w = f.call(t, "POST", base, body, editor)
	expect(t, w, 200)
	if responseObject(t, w)["id"] != id {
		t.Fatal("idempotency created another schedule")
	}
	path := "/api/v1/personal-agents/schedules/" + id
	expect(t, f.call(t, "PATCH", path, `{"directive":"new instructions"}`, editor), 403)
	expect(t, f.call(t, "PATCH", path, `{"permission":"read_only"}`, f.token), 200)
	old, e := f.h.o.Agents.GetSchedule(ctx, id)
	if e != nil || old.Permission != "read_only" || old.NextRunAt == nil {
		t.Fatal(old, e)
	}
	expect(t, f.call(t, "PATCH", path, `{"enabled":false}`, editor), 200)
	expect(t, f.call(t, "PATCH", path, `{"enabled":true}`, editor), 200)
	resumed, e := f.h.o.Agents.GetSchedule(ctx, id)
	if e != nil || resumed.ArmedAt == nil {
		t.Fatal(resumed, e)
	}
	expect(t, f.call(t, "PATCH", path, `{"timezone":"Mars/Phobos"}`, editor), 400)
	expect(t, f.call(t, "PATCH", path, `{"timezone":"Local"}`, editor), 400)
	expect(t, f.call(t, "DELETE", path, "", editor), 200)
	expect(t, f.call(t, "GET", base, "", editor), 200)
}
func TestHTTPActualDocumentsReportContainmentAndStrictUTF8(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	base := "/api/v1/personal-agents/" + f.agent.ID
	w := f.call(t, "GET", base+"/context", "", f.token)
	expect(t, w, 200)
	if responseObject(t, w)["version"] != "missing" {
		t.Fatal(w.Body.String())
	}
	w = f.call(t, "PUT", base+"/context", `{"version":"missing","content":"private context"}`, f.token)
	expect(t, w, 200)
	version := responseObject(t, w)["version"].(string)
	expect(t, f.call(t, "PUT", base+"/context", `{"version":"missing","content":"stale"}`, f.token), 409)
	if content, v, e := f.h.o.Agents.Context(ctx, f.agent.ID); e != nil || content != "private context" || v != version {
		t.Fatal(content, v, e)
	}
	w = f.call(t, "GET", base+"/memory", "", f.token)
	expect(t, w, 200)
	memoryVersion := responseObject(t, w)["version"].(string)
	if len(memoryVersion) != 64 {
		t.Fatal("source missing-file memory version must bind its directory", memoryVersion)
	}
	w = f.call(t, "PUT", base+"/memory", jsonBody(map[string]any{"version": memoryVersion, "content": "# Notes\n- [run] original\n"}), f.token)
	expect(t, w, 200)
	doc := responseObject(t, w)
	edit := jsonBody(map[string]any{"version": doc["version"], "line": 1, "raw": "- [run] original", "text": "changed"})
	w = f.call(t, "POST", base+"/memories/edit", edit, f.token)
	expect(t, w, 200)
	expect(t, f.call(t, "POST", base+"/memories/edit", edit, f.token), 409)
	w = f.call(t, "GET", base+"/memories", "", f.token)
	expect(t, w, 200)
	items := responseObject(t, w)["items"].([]any)
	if items[0].(map[string]any)["text"] != "changed" || items[0].(map[string]any)["source"] != "run" {
		t.Fatal(items)
	}
	root := filepath.Join(f.data, "personal")
	if e := os.MkdirAll(root, 0755); e != nil {
		t.Fatal(e)
	}
	report := filepath.Join(root, "report.md")
	if e := os.WriteFile(report, []byte("# actual private report"), 0600); e != nil {
		t.Fatal(e)
	}
	run, e := f.h.o.Agents.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: f.agent.ID, WorkspaceID: f.workspace.ID, Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	rel := "report.md"
	if e := f.h.o.Agents.FinishRun(ctx, run.ID, personalagentsrepo.FinishAgentRun{Status: "ok", ReportPath: &report, ReportRel: &rel}); e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/personal-agents/runs/" + run.ID + "/report"
	w = f.call(t, "GET", path, "", f.token)
	expect(t, w, 200)
	if w.Body.String() != "# actual private report" || w.Header().Get("Content-Type") != "text/markdown; charset=utf-8" {
		t.Fatal(w.Body.String(), w.Header())
	}
	expect(t, f.call(t, "HEAD", path, "", f.token), 200)
	outside := filepath.Join(t.TempDir(), "outside.md")
	if e := os.WriteFile(outside, []byte("outside"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(report); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, report); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "GET", path, "", f.token), 403)
	if e := os.Remove(report); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(report, []byte{255}, 0600); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "GET", path, "", f.token), 500)
}
func TestHTTPActualRoomsBoundAgentIdentityMessagesAndEvents(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	w := f.call(t, "POST", "/api/v1/workspaces/"+f.workspace.ID+"/agent-rooms", `{"name":"  Standup  "}`, f.token)
	expect(t, w, 200)
	room := responseObject(t, w)["id"].(string)
	base := "/api/v1/agent-rooms/" + room
	sid, managed := f.session(t, f.agent, f.user.ID, false)
	expect(t, f.call(t, "POST", base+"/messages", `{"text":"before membership"}`, managed), 403)
	expect(t, f.call(t, "GET", base+"/messages", "", managed), 403)
	expect(t, f.call(t, "POST", base+"/members", jsonBody(map[string]any{"agent_id": f.agent.ID}), f.token), 200)
	sub := f.bus.Subscribe()
	defer sub.Close()
	w = f.call(t, "POST", base+"/messages", `{"text":"  actual agent post  "}`, managed)
	expect(t, w, 200)
	msg := responseObject(t, w)
	if msg["author_kind"] != "agent" || msg["author_id"] != f.agent.ID || msg["text"] != "actual agent post" {
		t.Fatal(msg)
	}
	event, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	ev, ok := event.(events.AgentRoomMessage)
	if !ok || ev.MessageID != msg["id"] || ev.RoomID != room || ev.CreatedAt != msg["created_at"] {
		t.Fatal(event)
	}
	expect(t, f.call(t, "POST", "/api/v1/agent-rooms/missing/messages", `{"text":"x","session_id":"some-other-session"}`, managed), 403)
	w = f.call(t, "POST", base+"/messages", jsonBody(map[string]any{"text": strings.Repeat("é", 8192)}), f.token)
	expect(t, w, 200)
	expect(t, f.call(t, "POST", base+"/messages", jsonBody(map[string]any{"text": strings.Repeat("é", 8193)}), f.token), 400)
	w = f.call(t, "GET", base+"/messages?tail=true&limit=1", "", managed)
	expect(t, w, 200)
	var rows []personalagentsrepo.AgentRoomMessage
	if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 1 || rows[0].AuthorKind != "user" {
		t.Fatal(rows, e)
	}
	expect(t, f.call(t, "GET", base+"/messages?limit=no", "", managed), 400)
	expect(t, f.call(t, "GET", base+"/messages?tail=true&tail=false", "", managed), 400)
	_, editor := f.member(t, "room-editor", workspaces.Editor)
	expect(t, f.call(t, "POST", base+"/messages", jsonBody(map[string]any{"text": "cannot act as owner session", "session_id": sid}), editor), 403)
	if _, e := f.h.o.Rooms.ListMessages(ctx, room, nil, 100); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "GET", "/api/v1/workspaces/"+f.workspace.ID+"/agent-rooms", "", f.token), 200)
	expect(t, f.call(t, "PATCH", base, `{"name":"Renamed"}`, f.token), 200)
	expect(t, f.call(t, "GET", base, "", f.token), 200)
	expect(t, f.call(t, "DELETE", base+"/members/"+f.agent.ID, "", f.token), 200)
	expect(t, f.call(t, "DELETE", base, "", f.token), 200)
}
func TestHTTPAutonomySourceMergePrimaryOwnerAndDeepIgnoredAny(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	base := "/api/v1/personal-agents/" + f.agent.ID
	cfg := personalagentsrepo.DefaultAgentAutonomy()
	stamp := chronotime.Now().RFC3339()
	cfg.Goals = []personalagentsrepo.StandingGoal{{ID: "g", Text: "old goal", Enabled: true, LastRunAt: &stamp}}
	if e := f.h.o.Agents.SaveAutonomy(ctx, f.agent.ID, cfg); e != nil {
		t.Fatal(e)
	}
	_, editor := f.member(t, "autonomy-editor", workspaces.Editor)
	expect(t, f.call(t, "PUT", base+"/autonomy", `{"goals":[{"id":"g","text":"old goal","enabled":false}],"proactive":{"enabled":true,"runs_per_day":99,"max_minutes":0},"primary":true}`, editor), 200)
	saved, e := f.h.o.Agents.Autonomy(ctx, f.agent.ID)
	if e != nil || saved.Proactive.RunsPerDay != 24 || saved.Proactive.MaxMinutes != 1 || saved.Goals[0].LastRunAt == nil || *saved.Goals[0].LastRunAt != stamp {
		t.Fatal(saved, e)
	}
	expect(t, f.call(t, "PUT", base+"/autonomy", `{"goals":[{"text":"changed owner instructions"}]}`, editor), 403)
	deep := strings.Repeat("[", 12000) + "0" + strings.Repeat("]", 12000)
	expect(t, f.call(t, "PUT", base+"/autonomy", `{"rules":[{"text":"Ask before touching prod","ignored":`+deep+`}]}`, f.token), 200)
	expect(t, f.call(t, "PUT", base+"/autonomy", `{"goals":null,"rules":null,"primary":null}`, f.token), 200)
	otherIn := personalagentsrepo.NewPersonalAgentDefaults(f.workspace.ID, "another primary")
	other, e := f.h.o.Agents.Create(ctx, otherIn)
	if e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "PUT", "/api/v1/personal-agents/"+other.ID+"/autonomy", `{"primary":true}`, editor), 200)
	previous, e := f.h.o.Agents.Autonomy(ctx, f.agent.ID)
	if e != nil || previous.Primary {
		t.Fatal("prior primary not cleared", previous, e)
	}
}
func TestHTTPActivityActualRingApprovalsEpochAndClippedRun(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	base := "/api/v1/personal-agents/" + f.agent.ID
	run, e := f.h.o.Agents.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: f.agent.ID, WorkspaceID: f.workspace.ID, Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.ExecContext(ctx, "UPDATE personal_agent_runs SET summary=? WHERE id=?", strings.Repeat("é", 200), run.ID); e != nil {
		t.Fatal(e)
	}
	approval, e := mcprepo.NewApprovals(f.store).Create(ctx, mcp.NewApproval{WorkspaceID: &f.workspace.ID, Kind: "tool_call", Title: "Actual private approval", ArgsRedactedJSON: "{}"})
	if e != nil {
		t.Fatal(e)
	}
	activity := f.policy.Activity()
	activity.RecordToolCall(f.workspace.ID, f.agent.ID, "private-session", "db_query", agentpolicy.Gate{Kind: agentpolicy.Pass})
	activity.RecordApprovalWaiting(f.workspace.ID, f.agent.ID, nil, "db_query", approval.ID)
	w := f.call(t, "GET", base+"/activity", "", f.token)
	expect(t, w, 200)
	body := responseObject(t, w)
	seq := uint64(body["seq"].(float64))
	if body["epoch"] != "private-personal-agent" || body["reset"] != false || len(body["approvals"].([]any)) != 1 {
		t.Fatal(body)
	}
	current := body["now"].(map[string]any)["run"].(map[string]any)
	summary := current["summary"].(string)
	if len(summary) != 283 || !strings.HasSuffix(summary, "…") {
		t.Fatal("UTF8 byte-clipped source summary", len(summary), summary)
	}
	path := base + "/activity?after_seq=" + fmt.Sprint(seq) + "&epoch=private-personal-agent&runs=false"
	w = f.call(t, "GET", path, "", f.token)
	expect(t, w, 200)
	body = responseObject(t, w)
	if body["runs"] != nil || len(body["items"].([]any)) != 0 || len(body["approvals"].([]any)) != 1 || body["seq"] != float64(seq) || body["reset"] != false {
		t.Fatal(body)
	}
	w = f.call(t, "GET", base+"/activity?after_seq="+fmt.Sprint(seq)+"&epoch=old-daemon", "", f.token)
	expect(t, w, 200)
	body = responseObject(t, w)
	if body["reset"] != true || len(body["items"].([]any)) != 2 {
		t.Fatal(body)
	}
	expect(t, f.call(t, "GET", base+"/activity?after_seq=-1", "", f.token), 400)
}
func TestHTTPResetSourceEditorPermissionOwnedFileRemovalAndPreservedDirectories(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	base := "/api/v1/personal-agents/" + f.agent.ID
	_, editor := f.member(t, "reset-editor", workspaces.Editor)
	report := filepath.Join(t.TempDir(), "owned-private-report.md")
	if e := os.WriteFile(report, []byte("owned"), 0600); e != nil {
		t.Fatal(e)
	}
	emptyDirectory := t.TempDir()
	for _, path := range []string{report, emptyDirectory} {
		run, e := f.h.o.Agents.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: f.agent.ID, WorkspaceID: f.workspace.ID, Trigger: "manual"})
		if e != nil {
			t.Fatal(e)
		}
		if e := f.h.o.Agents.FinishRun(ctx, run.ID, personalagentsrepo.FinishAgentRun{Status: "ok", ReportPath: &path}); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := f.h.o.Agents.CreateSchedule(ctx, personalagentsrepo.NewAgentSchedule{AgentID: f.agent.ID, Schedule: json.RawMessage(`{"cadence":"interval","every_min":15}`), Timezone: "UTC", Enabled: true}); e != nil {
		t.Fatal(e)
	}
	cfg := personalagentsrepo.DefaultAgentAutonomy()
	stamp := chronotime.Now().RFC3339()
	cfg.Goals = []personalagentsrepo.StandingGoal{{ID: "keep", Text: "Retained goal", Enabled: true, LastRunAt: &stamp}}
	cfg.Rules = []personalagentsrepo.AgentRule{{ID: "r", Text: "Retained rule"}}
	if e := f.h.o.Agents.SaveAutonomy(ctx, f.agent.ID, cfg); e != nil {
		t.Fatal(e)
	}
	if _, e := f.h.o.Agents.SaveContext(ctx, f.agent.ID, "missing", "retained user context"); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "POST", base+"/reset", `{"confirm":"wrong"}`, editor), 400)
	claim := personalagents.ClaimIdle(f.agent.ID)
	if claim == nil {
		t.Fatal("private claim busy")
	}
	expect(t, f.call(t, "POST", base+"/reset", jsonBody(map[string]any{"confirm": f.agent.Name}), editor), 409)
	claim.Release()
	expect(t, f.call(t, "POST", base+"/reset", jsonBody(map[string]any{"confirm": f.agent.Name}), editor), 200)
	if _, e := os.Stat(report); !os.IsNotExist(e) {
		t.Fatal("source returned report not removed", e)
	}
	if st, e := os.Stat(emptyDirectory); e != nil || !st.IsDir() {
		t.Fatal("remove_file must preserve a directory", e)
	}
	rows, e := f.h.o.Agents.ListRuns(ctx, f.agent.ID, 100)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	schedules, e := f.h.o.Agents.ListSchedules(ctx, f.agent.ID)
	if e != nil || len(schedules) != 0 {
		t.Fatal(schedules, e)
	}
	cfg, e = f.h.o.Agents.Autonomy(ctx, f.agent.ID)
	if e != nil || len(cfg.Goals) != 1 || cfg.Goals[0].LastRunAt != nil || len(cfg.Rules) != 1 {
		t.Fatal(cfg, e)
	}
	root, e := f.engine.AgentDirectory(f.agent)
	if e != nil {
		t.Fatal(e)
	}
	doc, e := assistantdocs.ReadMemory(root)
	if e != nil || doc.Content != personalagents.SeedNotes(f.agent.Name) {
		t.Fatal(doc, e)
	}
	if content, _, e := f.h.o.Agents.Context(ctx, f.agent.ID); e != nil || content != "retained user context" {
		t.Fatal("source reset keeps context", content, e)
	}
}
func TestHTTPActualEngineQueuedRunCancellationAndChatReuseWithoutExecution(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	base := "/api/v1/personal-agents/" + f.agent.ID
	release, e := f.pool.Acquire(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	w := f.call(t, "POST", base+"/run", "", f.token)
	expect(t, w, 200)
	id := responseObject(t, w)["id"].(string)
	expect(t, f.call(t, "POST", base+"/run", "", f.token), 409)
	expect(t, f.call(t, "POST", "/api/v1/personal-agents/runs/"+id+"/cancel", "", f.token), 200)
	deadline := time.Now().Add(2 * time.Second)
	for {
		r, e := f.h.o.Agents.GetRun(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		if r.Status != "running" {
			if r.Status != "canceled" {
				t.Fatal(r)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queued actual engine cancellation did not settle")
		}
		time.Sleep(time.Millisecond)
	}
	expect(t, f.call(t, "POST", "/api/v1/personal-agents/runs/"+id+"/cancel", "", f.token), 409)
	sid, _ := f.session(t, f.agent, f.user.ID, false)
	if e := f.h.o.Agents.SetChatSession(ctx, f.agent.ID, &sid); e != nil {
		t.Fatal(e)
	}
	w = f.call(t, "POST", base+"/chat-session", "", f.token)
	expect(t, w, 200)
	body := responseObject(t, w)
	if body["created"] != false || body["session_id"] != sid {
		t.Fatal(body)
	}
	expect(t, f.call(t, "POST", base+"/goals/missing/run", "", f.token), 404)
	expect(t, f.call(t, "GET", base+"/runs", "", f.token), 200)
}
func TestHTTPSourceAgentCreateDefaultsRawValuesAndDeleteCascade(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	list := "/api/v1/workspaces/" + f.workspace.ID + "/personal-agents"
	outsideWorkspace := t.TempDir()
	w := f.call(t, "POST", list, jsonBody(map[string]any{"name": "  New Agent  ", "cwd": outsideWorkspace, "provider": " custom_1 "}), f.token)
	expect(t, w, 200)
	created := responseObject(t, w)
	id := created["id"].(string)
	if created["name"] != "New Agent" || created["provider"] != " custom_1 " || created["cwd"] != outsideWorkspace || created["enabled"] != true || created["created_by"] != f.user.ID {
		t.Fatal(created)
	}
	expect(t, f.call(t, "POST", list, `{"name":"  "}`, f.token), 400)
	path := "/api/v1/personal-agents/" + id
	expect(t, f.call(t, "PATCH", path, `{"name":"","provider":""}`, f.token), 200)
	current, e := f.h.o.Agents.Get(ctx, id)
	if e != nil || current.Name != "" || current.Provider != "" {
		t.Fatal("source PATCH does not add create defaults or name validation", current, e)
	}
	run, e := f.h.o.Agents.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: id, WorkspaceID: f.workspace.ID, Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "DELETE", path, "", f.token), 409)
	if e := f.h.o.Agents.FinishRun(ctx, run.ID, personalagentsrepo.FinishAgentRun{Status: "ok"}); e != nil {
		t.Fatal(e)
	}
	room, e := f.h.o.Rooms.Create(ctx, f.workspace.ID, "kept transcript", &f.user.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e := f.h.o.Rooms.AddMember(ctx, room.ID, id); e != nil {
		t.Fatal(e)
	}
	msg, e := f.h.o.Rooms.AddMessage(ctx, personalagentsrepo.NewRoomMessage{RoomID: room.ID, AuthorKind: "agent", AuthorID: id, Text: "kept after agent deletion"})
	if e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "DELETE", path, "", f.token), 200)
	if _, e := f.h.o.Agents.Get(ctx, id); e == nil {
		t.Fatal("agent row retained")
	}
	members, e := f.h.o.Rooms.ListMembers(ctx, room.ID)
	if e != nil || len(members) != 0 {
		t.Fatal(members, e)
	}
	messages, e := f.h.o.Rooms.ListMessages(ctx, room.ID, nil, 100)
	if e != nil || len(messages) != 1 || messages[0].ID != msg.ID {
		t.Fatal("source transcript must survive", messages, e)
	}
}
func TestHTTPActualChatReusesCallerNewestWithoutTakingForeignPin(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	path := "/api/v1/personal-agents/" + f.agent.ID + "/chat-session"
	pinned, _ := f.session(t, f.agent, f.user.ID, false)
	if e := f.h.o.Agents.SetChatSession(ctx, f.agent.ID, &pinned); e != nil {
		t.Fatal(e)
	}
	user, token := f.member(t, "chat-editor", workspaces.Editor)
	_, _ = f.session(t, f.agent, user.ID, false)
	newest, _ := f.session(t, f.agent, user.ID, false)
	w := f.call(t, "POST", path, "", token)
	expect(t, w, 200)
	obj := responseObject(t, w)
	if obj["session_id"] != newest || obj["created"] != false {
		t.Fatal(obj)
	}
	stored, e := f.h.o.Agents.Get(ctx, f.agent.ID)
	if e != nil || stored.ChatSessionID == nil || *stored.ChatSessionID != pinned {
		t.Fatal("foreign pinned session changed", stored, e)
	}
}
func TestHTTPAutonomyWriteInvalidatesActualSharedToolPolicy(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := context.Background()
	_, token := f.session(t, f.agent, f.user.ID, false)
	credential, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	args := map[string]any{"cluster": "prod-eu"}
	if gate, _ := f.policy.Evaluate(ctx, credential, "k8s_action", args, nil); gate.Kind != agentpolicy.Pass {
		t.Fatal(gate)
	}
	w := f.call(t, "PUT", "/api/v1/personal-agents/"+f.agent.ID+"/autonomy", `{"rules":[{"text":"Ask before touching production"}]}`, f.token)
	expect(t, w, 200)
	if gate, _ := f.policy.Evaluate(ctx, credential, "k8s_action", args, nil); gate.Kind != agentpolicy.ForceApproval || gate.Risk != "agent_rule" {
		t.Fatal("HTTP write did not invalidate actual cached agent rule policy", gate)
	}
}
func TestHTTPConstructorBorrowedIdentityAndStaticPriority(t *testing.T) {
	f := httpFixtureNew(t)
	for _, mutate := range []func(*Options){func(o *Options) { o.Engine = nil }, func(o *Options) { o.Resolve = nil }, func(o *Options) { o.Policy = nil }, func(o *Options) { o.Rooms = personalagentsrepo.NewRooms(&state.Store{}) }, func(o *Options) { o.Manager = &sessionmanager.Manager{} }} {
		o := f.h.o
		mutate(&o)
		if _, e := New(o); e == nil {
			t.Fatal("missing/mixed actual authority accepted")
		}
	}
	expect(t, f.call(t, "GET", "/api/v1/personal-agents/schedules/schedules", "", f.token), 405)
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("HTTP constructor closed borrowed state", e)
	}
}
