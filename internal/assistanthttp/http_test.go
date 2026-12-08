package assistanthttp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/agentrun"
	"otto/internal/assistant"
	"otto/internal/assistantrepo"
	"otto/internal/auth"
	"otto/internal/automation"
	"otto/internal/channels"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/memory"
	"otto/internal/meta"
	"otto/internal/notifications"
	"otto/internal/orchestrator"
	"otto/internal/personalagents"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/sessiontranscript"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
)

type httpFixture struct {
	handler              *Handler
	runtime              *assistant.Runtime
	store                *state.Store
	tokens               *auth.Repo
	root, viewer         identity.User
	rootToken, viewToken string
}

func fixture(t *testing.T) *httpFixture {
	t.Helper()
	ctx := context.Background()
	data, home := t.TempDir(), t.TempDir()
	t.Logf("private no-process HTTP fixture test_pid=%d HOME=%q DataDir=%q", os.Getpid(), home, data)
	store, e := state.Open(ctx, filepath.Join(data, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	people := identity.New(store)
	root, e := people.Create(ctx, "private-http-root", "unused-private-hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	viewer, e := people.Create(ctx, "private-http-viewer", "unused-private-hash", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if _, e = workspaces.New(store).EnsureScratch(ctx, home); e != nil {
		t.Fatal(e)
	}
	bus, _ := events.NewBus(128)
	t.Cleanup(bus.Close)
	absent := filepath.Join(data, "never-execute-any-provider")
	overrides := map[string]meta.ProviderOverride{}
	for _, provider := range []string{"claude", "codex", "agy", "shell"} {
		overrides[provider] = meta.ProviderOverride{Cmd: absent, Args: []string{}, ResumeArgs: []string{}}
	}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: func(key string) (string, bool) {
		switch key {
		case "HOME", "USERPROFILE":
			return home, true
		case "SHELL":
			return absent, true
		case "PATH":
			return "", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{DataDir: data, Home: home, Isolated: true, IngestBase: "http://127.0.0.1:0", PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		panic("nonprocess HTTP fixture reached native creation boundary")
	})})
	contexts, e := contextengine.New(contextengine.Options{Library: contextengine.NewLibrary(t.TempDir()), ContextRoot: filepath.Join(home, "context"), Env: func(string) (string, bool) { return "", false }})
	if e != nil {
		t.Fatal(e)
	}
	resolver, e := sessiontranscript.New(sessiontranscript.Options{Manager: manager, Sessions: sessionsrepo.New(store), Roots: transcript.RootsEnv{Explicit: filepath.Join(home, "claude") + ":" + filepath.Join(home, "codex"), Isolated: true}})
	if e != nil {
		t.Fatal(e)
	}
	turns := agentrun.NewService(manager)
	t.Cleanup(func() { turns.Close(ctx) })
	env := [][2]string{}
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		env = append(env, [2]string{key, ""})
	}
	env = append(env, [2]string{"HOME", home}, [2]string{"USERPROFILE", home}, [2]string{"SHELL", absent}, [2]string{"PATH", ""}, [2]string{"TMPDIR", home})
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: absent, Home: home, Env: env, Lifecycle: ctx, Roots: transcript.TranscriptRoots{}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runner.Close)
	delivery, e := reportdelivery.New(ctx, reportdelivery.Options{Store: store, Secrets: secrets.NewFileStore(t.TempDir()), Transports: channels.NewTransports(channels.TransportOptions{})})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(delivery.Close)
	noticeRepo, e := notifications.New(store)
	if e != nil {
		t.Fatal(e)
	}
	noticeService, e := notifications.NewService(noticeRepo, bus)
	if e != nil {
		t.Fatal(e)
	}
	notices, e := automation.NewRunNotices(ctx, automation.RunNoticeOptions{Store: store, Notifications: noticeService, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(notices.Close)
	policy, e := agentpolicy.New(agentpolicy.Options{Store: store, Events: bus, BootID: "private-assistant-http"})
	if e != nil {
		t.Fatal(e)
	}
	engine, e := personalagents.NewEngine(ctx, personalagents.EngineOptions{Store: store, Manager: manager, Turns: turns, Contexts: contexts, Orchestrator: orchestrator.NewOrchestrator(runner), Delivery: delivery, Notices: notices, Policy: policy, Events: bus, DataDir: data, Home: home, LookupEnv: func(string) (string, bool) { return "", false }, Pool: personalagents.NewRunPool(1)})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { engine.Close(ctx) })
	facts, e := memory.New(store)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(facts.Close)
	runtime, e := assistant.NewRuntime(ctx, assistant.RuntimeOptions{Threads: assistant.ThreadOptions{Store: store, Manager: manager, Events: bus, Contexts: contexts, Transcripts: resolver, DataDir: data}, Memory: facts, Engine: engine, Policy: policy, Home: &home})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { runtime.Close(ctx) })
	tokens := auth.New(store)
	rootToken, e := tokens.Issue(ctx, root.ID)
	if e != nil {
		t.Fatal(e)
	}
	viewToken, e := tokens.Issue(ctx, viewer.ID)
	if e != nil {
		t.Fatal(e)
	}
	handler, e := New(Options{Runtime: runtime, Resolve: func(r *http.Request) (auth.Context, error) {
		return tokens.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Policy: NewPolicy(runtime)})
	if e != nil {
		t.Fatal(e)
	}
	return &httpFixture{handler, runtime, store, tokens, root, viewer, rootToken, viewToken}
}
func (f *httpFixture) request(method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}
func TestSourceFeatureHEADPreviewAndPersonalOwnerBoundaries(t *testing.T) {
	f := fixture(t)
	w := f.request("GET", "/api/v1/assistant/threads", "", f.viewToken)
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("HEAD", "/api/v1/assistant/threads", "", f.viewToken)
	if w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal("HEAD requires source Agents Edit", w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/assistant/route/preview", `{"text":"private question"}`, f.viewToken)
	if w.Code != 200 {
		t.Fatal("preview View", w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/assistant/threads", `{"title":"private","provider":" claude ","model":" sonnet "}`, f.rootToken)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var row struct {
		ID, Provider string
		Model        *string
	}
	if e := json.Unmarshal(w.Body.Bytes(), &row); e != nil || row.Provider != "claude" || row.Model == nil || *row.Model != " sonnet " {
		t.Fatal(row, e)
	}
	w = f.request("GET", "/api/v1/assistant/threads/"+row.ID, "", f.viewToken)
	if w.Code != 404 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatal("owner lookup", w.Code, w.Body.String())
	}
	w = f.request("GET", "/api/v1/assistant/threads/missing%2Fchild", "", f.rootToken)
	if w.Code != 404 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatal("escaped id routed once", w.Code, w.Body.String())
	}
}
func TestSourceTypedExtractionQueryAndOptionalDecisionBody(t *testing.T) {
	f := fixture(t)
	for _, test := range []struct {
		body   string
		status int
	}{{`{"title":"a","title":"b"}`, 422}, {`{"title":"\ud800"}`, 400}, {`{"unknown":"\ud800"}`, 200}, {`[]`, 200}} {
		w := f.request("POST", "/api/v1/assistant/threads", test.body, f.rootToken)
		if w.Code != test.status {
			t.Fatal(test, w.Code, w.Body.String())
		}
	}
	w := f.request("GET", "/api/v1/assistant/threads?limit=1&limit=2", "", f.rootToken)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "duplicate field `limit`") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/assistant/tasks/missing/unknown", `{`, f.rootToken)
	if w.Code != 400 {
		t.Fatal("JSON extraction before action", w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/assistant/tasks/missing/unknown", "", f.rootToken)
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/assistant/threads/missing/route", `[]`, f.rootToken)
	if w.Code != 422 {
		t.Fatal("non-default positional provider slot", w.Code, w.Body.String())
	}
}

type untouchedBody struct{ reads, closes int }

func (b *untouchedBody) Read([]byte) (int, error) { b.reads++; return 0, io.EOF }
func (b *untouchedBody) Close() error             { b.closes++; return nil }
func TestSourceCredentialClassesBeforePathAndBodyExtraction(t *testing.T) {
	f := fixture(t)
	ctx := context.Background()
	mcp, e := f.tokens.IssueMCPToken(ctx, f.root.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := f.tokens.IssueShareToken(ctx, f.root.ID, "private-session", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, test := range []struct {
		token  string
		status int
	}{{"", 401}, {mcp, 403}, {share, 403}} {
		body := &untouchedBody{}
		r := httptest.NewRequest("POST", "/api/v1/assistant/threads/%FF/turns", body)
		r.Header.Set("Content-Type", "application/json")
		if test.token != "" {
			r.Header.Set("Authorization", "Bearer "+test.token)
		}
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		if w.Code != test.status || body.reads != 0 || body.closes != 0 {
			t.Fatal(test.status, w.Code, body, w.Body.String())
		}
	}
	w := f.request("GET", "/api/v1/assistant/threads/%FF", "", f.rootToken)
	if w.Code != 400 || w.Body.String() != "Invalid URL: Invalid UTF-8 in `id`" {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceMemoryProfileCASAndActualAttachmentLifecycle(t *testing.T) {
	f := fixture(t)
	w := f.request("GET", "/api/v1/assistant/memory", "", f.rootToken)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var view struct{ Profile struct{ Version string } }
	if e := json.Unmarshal(w.Body.Bytes(), &view); e != nil {
		t.Fatal(e)
	}
	body, _ := json.Marshal(map[string]any{"profile": map[string]any{"content": "private profile", "version": view.Profile.Version}})
	w = f.request("PUT", "/api/v1/assistant/memory", string(body), f.rootToken)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("PUT", "/api/v1/assistant/memory", string(body), f.rootToken)
	if w.Code != 409 {
		t.Fatal("profile CAS", w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/assistant/memory", `{"text":"private fact"}`, f.rootToken)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/assistant/threads", `{}`, f.rootToken)
	var thread struct{ ID string }
	json.Unmarshal(w.Body.Bytes(), &thread)
	w = f.request("POST", "/api/v1/assistant/threads/"+thread.ID+"/attachments", `{"name":"fixture.txt","content_base64":"Zml4dHVyZQ=="}`, f.rootToken)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var file struct{ Path string }
	json.Unmarshal(w.Body.Bytes(), &file)
	if _, e := os.Stat(file.Path); e != nil {
		t.Fatal(e)
	}
	w = f.request("DELETE", "/api/v1/assistant/threads/"+thread.ID, "", f.rootToken)
	if w.Code != 200 || w.Body.String() != `{"ok":true}` {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e := os.Stat(file.Path); !os.IsNotExist(e) {
		t.Fatal("attachment not removed", e)
	}
}

func TestSourceAllBindingsAndMethodSelectionRemainAuthenticated(t *testing.T) {
	f := fixture(t)
	// This is the source routes() inventory, independently listed rather than
	// iterating the production table, including implicit HEAD on every GET.
	expected := []struct{ path, methods string }{
		{"/threads", "GET POST"}, {"/threads/id", "GET PATCH DELETE"}, {"/threads/id/turns", "GET POST"}, {"/threads/id/attachments", "POST"}, {"/threads/id/route", "POST"}, {"/threads/id/delegate", "POST"}, {"/route/preview", "POST"}, {"/needs-you", "GET"}, {"/tasks", "GET POST"}, {"/tasks/id", "GET"}, {"/tasks/id/approve", "POST"}, {"/memory", "GET PUT POST"}, {"/memory/undo", "POST"}, {"/memory/import/hermes", "GET POST"}, {"/memory/id", "DELETE"}, {"/memory/id/accept", "POST"}, {"/forget", "POST"}, {"/routing", "GET PUT"}, {"/limits", "GET"}, {"/agent/recall", "POST"},
	}
	explicit, heads := 0, 0
	for _, test := range expected {
		for _, method := range strings.Fields(test.methods) {
			explicit++
			w := f.request(method, "/api/v1/assistant"+test.path, "{", "")
			if w.Code != 401 {
				t.Fatal(method, test.path, w.Code, w.Body.String())
			}
			if method == "GET" {
				heads++
				w = f.request("HEAD", "/api/v1/assistant"+test.path, "{", "")
				if w.Code != 401 || w.Body.Len() != 0 {
					t.Fatal("HEAD", test.path, w.Code, w.Body.String())
				}
			}
		}
	}
	if explicit != 29 || heads != 10 {
		t.Fatal(explicit, heads)
	}
	w := f.request("PUT", "/api/v1/assistant/threads", "{", "")
	if w.Code != 405 || w.Header().Get("Allow") != "GET,HEAD,POST" || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	if w = f.request("GET", "/api/v1/assistant/threads/", "", f.rootToken); w.Code != 404 || w.Body.Len() != 0 {
		t.Fatal("strict trailing slash", w.Code, w.Body.String())
	}
}

func TestSourcePinChipDoubleOptionSlotAndTaskActions(t *testing.T) {
	f := fixture(t)
	w := f.request("POST", "/api/v1/assistant/threads", `{"space_slot":2}`, f.rootToken)
	var thread struct {
		ID        string
		SpaceSlot *int64 `json:"space_slot"`
	}
	json.Unmarshal(w.Body.Bytes(), &thread)
	if w.Code != 200 || thread.SpaceSlot == nil || *thread.SpaceSlot != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	path := "/api/v1/assistant/threads/" + thread.ID
	w = f.request("PATCH", path, `{"title":" renamed "}`, f.rootToken)
	thread.SpaceSlot = nil
	json.Unmarshal(w.Body.Bytes(), &thread)
	if w.Code != 200 || thread.SpaceSlot == nil {
		t.Fatal("absent slot preserves", w.Code, w.Body.String())
	}
	w = f.request("PATCH", path, `{"space_slot":null}`, f.rootToken)
	json.Unmarshal(w.Body.Bytes(), &thread)
	if w.Code != 200 || thread.SpaceSlot != nil {
		t.Fatal("explicit null releases", w.Code, w.Body.String())
	}
	w = f.request("POST", path+"/route", `{"provider":" codex ","model":" private-model "}`, f.rootToken)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("POST", path+"/route", `{}`, f.rootToken)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("POST", path+"/route", `{}`, f.rootToken)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	turns, e := f.runtime.Repo().ListTurns(context.Background(), thread.ID, nil, 100)
	if e != nil || len(turns) != 2 || turns[0].Text != "Pinned to Codex ·  private-model . It takes over from the next message." || turns[1].Text != "Unpinned — Otto picks the model per message again." {
		t.Fatal(turns, e)
	}
	// Only the source five actions exist. Deny is a real question transition;
	// answer/reject are deliberately not aliases.
	task, e := f.runtime.Repo().CreateTask(context.Background(), assistantrepo.NewTask{OwnerUserID: f.root.ID, Kind: "task", State: "needs_you", Title: "private question", NeedsYou: json.RawMessage(`{"kind":"question","question":"private?","options":[]}`)})
	if e != nil {
		t.Fatal(e)
	}
	for _, action := range []string{"answer", "reject"} {
		w = f.request("POST", "/api/v1/assistant/tasks/"+task.ID+"/"+action, `{}`, f.rootToken)
		if w.Code != 404 || !strings.Contains(w.Body.String(), "action '") {
			t.Fatal(action, w.Code, w.Body.String())
		}
	}
	w = f.request("POST", "/api/v1/assistant/tasks/"+task.ID+"/deny", `{}`, f.rootToken)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"cancelled"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSourceManagedReadonlyFenceAndRWCarveout(t *testing.T) {
	f := fixture(t)
	for _, readOnly := range []bool{true, false} {
		raw, _ := json.Marshal(map[string]any{"read_only": readOnly})
		session, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "scratch", Kind: sessionmodel.Agent, Provider: "claude", Title: "persisted only", CWD: f.runtime.Home(), CreatedBy: f.root.ID, Meta: raw})
		if e != nil {
			t.Fatal(e)
		}
		token, _, e := f.tokens.IssueSessionAPIToken(context.Background(), f.root.ID, session.ID)
		if e != nil {
			t.Fatal(e)
		}
		body := &untouchedBody{}
		r := httptest.NewRequest("POST", "/api/v1/assistant/threads", body)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		if readOnly {
			f.handler.ServeHTTP(w, r)
			if w.Code != 403 || body.reads != 0 || body.closes != 0 {
				t.Fatal("source readonly before body", w.Code, body, w.Body.String())
			}
		} else {
			w = f.request("POST", "/api/v1/assistant/threads", `{"title":"RW managed allowed"}`, token)
			if w.Code != 200 {
				t.Fatal("no extra human-only restriction", w.Code, w.Body.String())
			}
		}
		w = f.request("GET", "/api/v1/assistant/threads", "", token)
		if w.Code != 200 {
			t.Fatal("managed reads", w.Code, w.Body.String())
		}
	}
}
func TestSourceMemoryReviewForgetUndoHermesAndRoutingHTTP(t *testing.T) {
	f := fixture(t)
	dir := assistant.HermesDirectory(f.runtime.Home())
	if dir == nil {
		t.Fatal("private captured home")
	}
	if e := os.MkdirAll(*dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(*dir, "USER.md")
	if e := os.WriteFile(path, []byte("- private imported profile fact\n"), 0600); e != nil {
		t.Fatal(e)
	}
	w := f.request("GET", "/api/v1/assistant/memory/import/hermes", "", f.rootToken)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/assistant/memory/import/hermes", "", f.rootToken)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"queued":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("GET", "/api/v1/assistant/memory?limit=10", "", f.rootToken)
	var view struct{ Pending []struct{ ID string } }
	if e := json.Unmarshal(w.Body.Bytes(), &view); w.Code != 200 || e != nil || len(view.Pending) != 1 {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	id := view.Pending[0].ID
	w = f.request("POST", "/api/v1/assistant/memory/"+id+"/accept", "", f.rootToken)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"accepted"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("DELETE", "/api/v1/assistant/memory/"+id, "", f.rootToken)
	var forgotten struct {
		UndoToken string `json:"undo_token"`
	}
	json.Unmarshal(w.Body.Bytes(), &forgotten)
	if w.Code != 200 || forgotten.UndoToken == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	raw, _ := json.Marshal(map[string]string{"undo_token": " " + forgotten.UndoToken + " "})
	w = f.request("POST", "/api/v1/assistant/memory/undo", string(raw), f.rootToken)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/assistant/forget", `{"query":"private imported"}`, f.rootToken)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"forgotten":[{"id":"`+id+`"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	b, e := os.ReadFile(path)
	if e != nil || string(b) != "- private imported profile fact\n" {
		t.Fatal("Hermes source untouched", e)
	}
	w = f.request("PUT", "/api/v1/assistant/routing", `{"memory_approval":true,"auto_failover":true}`, f.rootToken)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"memory_approval":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("GET", "/api/v1/assistant/routing", "", f.rootToken)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"memory_approval":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("GET", "/api/v1/assistant/limits", "", f.rootToken)
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceNegativeSendDelegateToolsAndQueryDoNotSpawn(t *testing.T) {
	f := fixture(t)
	for _, test := range []struct {
		path, body string
		status     int
	}{
		{"/threads/missing/turns", `{"text":" "}`, 400},
		{"/threads/missing/delegate", `{"agent_id":"missing","directive":"private"}`, 404},
		{"/agent/unknown", `{}`, 404},
		{"/agent/remember", `{}`, 400},
		{"/route/preview", `{"text":" "}`, 400},
		{"/tasks", `{"kind":"unrecognized","title":"private"}`, 400},
	} {
		w := f.request("POST", "/api/v1/assistant"+test.path, test.body, f.rootToken)
		if w.Code != test.status {
			t.Fatal(test, w.Code, w.Body.String())
		}
	}
	for _, test := range []struct {
		path   string
		status int
	}{
		{"/tasks?state=unknown", 400}, {"/threads?limit=9223372036854775808", 400}, {"/threads?limit=-9223372036854775809", 400}, {"/threads?limit=", 400}, {"/threads?limit=1&unknown=%FF&unknown=2", 200}, {"/threads?LIMIT=not-a-number", 200}, {"/threads?limit=1%2B", 400},
	} {
		w := f.request("GET", "/api/v1/assistant"+test.path, "", f.rootToken)
		if w.Code != test.status {
			t.Fatal(test, w.Code, w.Body.String())
		}
	}
}

func TestSourceDefaultJSONLimitAndAttachmentOverride(t *testing.T) {
	f := fixture(t)
	// A valid JSON object beyond Axum's ordinary 2MiB body limit is rejected
	// before its otherwise ignored field can change application behavior.
	body := `{"unknown":"` + strings.Repeat("x", 2*1024*1024) + `"}`
	w := f.request("POST", "/api/v1/assistant/threads", body, f.rootToken)
	if w.Code != 413 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/assistant/threads", `{}`, f.rootToken)
	var thread struct{ ID string }
	json.Unmarshal(w.Body.Bytes(), &thread)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	// The attachment route's actual 30MiB override accepts this >2MiB JSON
	// payload and writes the decoded bytes to its owned private inbox.
	encoded := strings.Repeat("eHh4", 600000)
	body = `{"name":"large-private.txt","content_base64":"` + encoded + `"}`
	w = f.request("POST", "/api/v1/assistant/threads/"+thread.ID+"/attachments", body, f.rootToken)
	var file struct {
		Path string
		Size int64
	}
	json.Unmarshal(w.Body.Bytes(), &file)
	if w.Code != 200 || file.Size != 1800000 {
		t.Fatal(w.Code, w.Body.String())
	}
	info, e := os.Stat(file.Path)
	if e != nil || info.Size() != file.Size {
		t.Fatal(info, e)
	}
}
