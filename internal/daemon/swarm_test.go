package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/issues"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"otto/internal/workspaces"
)

type swarmHostFixture struct {
	base      *usageHostFixture
	options   swarmHostOptions
	runtime   *swarmRuntime
	providers *meta.Registry
	handler   http.Handler
}

func newSwarmHostFixture(t *testing.T) *swarmHostFixture {
	t.Helper()
	f := newUsageHostFixture(t)
	ctx := f.ctx
	home := f.opts.Home
	data, e := ownedStateDirectory(ctx, f.store)
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("private no-process Swarm host test_pid=%d HOME=%q DataDir=%q", os.Getpid(), home, data)
	absent := filepath.Join(home, "must-never-execute-any-provider")
	lookup := func(k string) (string, bool) {
		switch k {
		case "HOME", "USERPROFILE":
			return home, true
		case "PATH":
			return "", true
		case "SHELL", "CLAUDE_BIN":
			return absent, true
		}
		return "", false
	}
	overrides := map[string]meta.ProviderOverride{}
	for _, p := range []string{"claude", "codex", "agy", "shell"} {
		overrides[p] = meta.ProviderOverride{Cmd: absent, Args: []string{}, ResumeArgs: []string{}}
	}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: lookup, ResolvesOnPath: func(string) bool { return false }})
	_, _ = f.manager.ShutdownAll(context.Background())
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, registry, sessionmanager.Options{Home: home, DataDir: data, Isolated: true, PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		panic("nonprocess Swarm host fixture reached native boundary")
	})})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	usage := f.compose(t)
	turns := agentrun.NewService(f.manager)
	t.Cleanup(func() { turns.Close(context.Background()) })
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: absent, Home: home, Lifecycle: ctx, Env: [][2]string{{"HOME", home}, {"PATH", ""}, {"SHELL", absent}}})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close()
	db := &databaseRuntime{assistant: &databaseAssistantRuntime{turns: turns}, orchestrator: &orchestratorRuntime{runner: runner, orchestrator: orchestrator.NewOrchestrator(runner)}}
	memory, e := composeMemory(ctx, f.store, BootOptions{Environment: []string{}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { memory.Close() })
	secret := secrets.NewFileStore(t.TempDir())
	library := contextengine.NewLibrary(t.TempDir())
	contexts, e := contextengine.New(contextengine.Options{Library: library, ContextRoot: filepath.Join(data, "context"), Env: lookup})
	if e != nil {
		t.Fatal(e)
	}
	proof, e := composeProof(ctx, f.store, f.tokens, f.policy, f.bus, secret, memory)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { proof.Close() })
	notifications, e := composeNotifications(ctx, f.store, f.tokens, f.bus)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { notifications.Close() })
	git := newTestDaemonGitStore(f.store)
	gitOpts := newTestDaemonGitOptions(absent, []string{"PATH=", "HOME=" + home})
	workflows, e := composeWorkflows(ctx, f.store, f.tokens, f.policy, f.manager, registry, f.bus, usage, workflowHostOptions{Home: home, APIOrigin: f.opts.APIOrigin, Git: git, GitOptions: gitOpts})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(workflows.Close)
	automation, e := composeAutomation(ctx, f.store, f.tokens, f.policy, f.manager, registry, f.bus, automationHostOptions{Home: home, TempDir: t.TempDir(), Database: db, Usage: usage, Proof: proof, Notifications: notifications, Workflows: workflows, Library: library, Secrets: secret})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(automation.Close)
	repo := swarmrepo.New(f.store)
	prod, e := composeProduct(ctx, f.store, f.tokens, f.policy, f.bus, productHostOptions{Swarm: repo, Repository: productrepo.New(f.store), Issues: issues.NewRepository(f.store), Secrets: secret, Manager: f.manager, Turns: turns, Library: library, Providers: registry, Usage: usage, Memory: memory, Home: home, TempDir: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { prod.Close(context.Background()) })
	o := swarmHostOptions{Repository: repo, Database: db, Automation: automation, Product: prod, Usage: usage, Library: library, Contexts: contexts, Git: git, Home: home, TempDir: t.TempDir(), LookupEnv: lookup, GitOptions: gitOpts}
	r, e := composeSwarm(ctx, f.store, f.tokens, f.policy, f.manager, registry, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := r.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	return &swarmHostFixture{f, o, r, registry, dispatchSwarm(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)}
}
func TestSwarmHostActualBorrowersAndSourceRoutes(t *testing.T) {
	f := newSwarmHostFixture(t)
	b := f.base
	r := f.runtime
	if r.started || r.recovered || r.scheduler != nil || r.repo != f.options.Repository || r.host.Bindings().Manager != b.manager || r.host.Bindings().Products != f.options.Product.repo {
		t.Fatal("constructor replaced authority or activated source work")
	}
	path := "/api/v1/workspaces/" + b.session.WorkspaceID + "/swarm/swarms"
	status(t, usageHostRequest(f.handler, "POST", path, `{`, ""), 401)
	out := usageHostRequest(f.handler, "POST", path, `{"name":"Actual host team"}`, b.token)
	status(t, out, 200)
	var row swarm.SwarmDetail
	if e := json.Unmarshal(out.Body.Bytes(), &row); e != nil || row.ID == "" {
		t.Fatal(row, e)
	}
	actual, e := r.repo.GetSwarm(b.ctx, row.ID)
	if e != nil || actual.CreatedBy != b.owner.ID {
		t.Fatal(actual, e)
	}
	status(t, usageHostRequest(f.handler, "POST", "/api/v1/ingest/swarm/board", `{`, ""), 400)
	status(t, usageHostRequest(f.handler, "POST", "/api/v1/ingest/swarm/board", `{"body":"private"}`, ""), 204)
	status(t, usageHostRequest(f.handler, "GET", "/not-swarm", "", ""), 418)
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	status(t, usageHostRequest(f.handler, "GET", path, "", b.token), 503)
	if e = b.store.Reader.PingContext(b.ctx); e != nil {
		t.Fatal("closed borrowed Store", e)
	}
	if !f.options.Automation.delivery.UsesStore(b.store) || !f.options.Product.service.UsesRepository(f.options.Product.repo) {
		t.Fatal("closed/replaced borrowed owners")
	}
	if b.manager.LiveCount() != 0 {
		t.Fatal("constructor/CRUD launched provider")
	}
}
func TestSwarmHostRecoveryOnceBeforeOwnedProducerStart(t *testing.T) {
	f := newSwarmHostFixture(t)
	b := f.base
	r := f.runtime
	ctx := b.ctx
	team, e := r.repo.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: b.session.WorkspaceID, Name: "Recovery", CreatedBy: b.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	agent, e := r.repo.CreateAgent(ctx, swarmrepo.NewAgent{SwarmID: team.ID, WorkspaceID: team.WorkspaceID, Name: "No schedule", Provider: "claude", CreatedBy: b.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	run, e := r.repo.CreateRun(ctx, swarmrepo.NewRun{SwarmID: team.ID, WorkspaceID: team.WorkspaceID, AgentID: agent.ID, Kind: "recruit", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	running := "running"
	if _, e = r.repo.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Status: &running}); e != nil {
		t.Fatal(e)
	}
	if e = r.Recover(ctx); e != nil {
		t.Fatal(e)
	}
	selected, e := r.repo.GetRun(ctx, run.ID)
	if e != nil || selected.Error == nil || *selected.Error != "Interrupted by a daemon restart — the coordinator will re-run the task." {
		t.Fatal(selected, e)
	}
	second, e := r.repo.CreateRun(ctx, swarmrepo.NewRun{SwarmID: team.ID, WorkspaceID: team.WorkspaceID, AgentID: agent.ID, Kind: "recruit", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.repo.UpdateRun(ctx, second.ID, swarmrepo.RunPatch{Status: &running}); e != nil {
		t.Fatal(e)
	}
	if e = r.Recover(ctx); e != nil {
		t.Fatal(e)
	}
	selected, e = r.repo.GetRun(ctx, second.ID)
	if e != nil || selected.Status != "running" {
		t.Fatal("recovery repeated after completion", selected, e)
	}
	config := json.RawMessage(`{"max_parallel_sessions":1}`)
	if _, e = r.repo.UpdateSwarm(ctx, team.ID, swarmrepo.SwarmPatch{Config: &config}); e != nil {
		t.Fatal(e)
	}
	if e = r.repo.SetSwarmStatus(ctx, team.ID, "active"); e != nil {
		t.Fatal(e)
	}
	project, e := r.repo.CreateProject(ctx, swarmrepo.NewProject{WorkspaceID: team.WorkspaceID, SwarmID: team.ID, Name: "Owned startup board", CreatedBy: b.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	task, e := r.repo.CreateTask(ctx, swarmrepo.NewTask{WorkspaceID: team.WorkspaceID, SwarmID: team.ID, ProjectID: project.ID, Title: "Capacity only; never execute", Status: "todo", Priority: "medium", AssigneeAgentID: &agent.ID, CreatedBy: b.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.Start(ctx); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(2 * time.Second)
	for r.host.WaitingFor(team.ID)[task.ID].Code != "capacity" {
		if time.Now().After(deadline) {
			t.Fatal("actual active coordinator did not report owned capacity", r.host.WaitingFor(team.ID))
		}
		time.Sleep(time.Millisecond)
	}
	scheduler := r.scheduler
	if !r.started || scheduler == nil {
		t.Fatal("no actual scheduler")
	}
	if e = r.Start(ctx); e != nil || r.scheduler != scheduler {
		t.Fatal("duplicate source activation", e)
	}
	if e = r.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if e = b.store.Reader.PingContext(ctx); e != nil {
		t.Fatal(e)
	}
}

type swarmHeldBody struct {
	read, interrupted, release, closed chan struct{}
	readOnce, interruptOnce            sync.Once
}

func (b *swarmHeldBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.read) })
	<-b.interrupted
	return 0, io.EOF
}
func (b *swarmHeldBody) Close() error {
	b.interruptOnce.Do(func() { close(b.interrupted) })
	<-b.release
	close(b.closed)
	return nil
}
func TestSwarmHostCloseJoinsOriginalBodyCallbackBeforeBorrowers(t *testing.T) {
	f := newSwarmHostFixture(t)
	b := f.base
	body := &swarmHeldBody{read: make(chan struct{}), interrupted: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
	request := httptest.NewRequest("POST", "/api/v1/workspaces/"+b.session.WorkspaceID+"/swarm/swarms", nil)
	request.Body = body
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+b.token)
	done := make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(httptest.NewRecorder(), request) }()
	select {
	case <-body.read:
	case <-time.After(time.Second):
		t.Fatal("actual JSON read not entered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	e := f.runtime.Close(ctx)
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("reported joined held callback", e)
	}
	if e = b.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed state closed during failed join", e)
	}
	select {
	case <-done:
		t.Fatal("handler released admission before callback joined")
	default:
	}
	close(body.release)
	if e = f.runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("HTTP not joined")
	}
}

type swarmUnreadBody struct{ closed atomic.Int32 }

func (b *swarmUnreadBody) Read([]byte) (int, error) {
	panic("auth-rejected or closed request body was read")
}
func (b *swarmUnreadBody) Close() error { b.closed.Add(1); return nil }

type swarmAuthWriter struct {
	header            http.Header
	writing, released chan struct{}
	entered, release  sync.Once
}

func (w *swarmAuthWriter) Header() http.Header { return w.header }
func (w *swarmAuthWriter) WriteHeader(int)     {}
func (w *swarmAuthWriter) Write(b []byte) (int, error) {
	w.entered.Do(func() { close(w.writing) })
	<-w.released
	return 0, context.Canceled
}
func (w *swarmAuthWriter) SetWriteDeadline(time.Time) error {
	w.release.Do(func() { close(w.released) })
	return nil
}
func TestSwarmHostRejectedBodyUntouchedWhileCancellationUnblocksAuthWriter(t *testing.T) {
	f := newSwarmHostFixture(t)
	b := f.base
	body := &swarmUnreadBody{}
	writer := &swarmAuthWriter{header: make(http.Header), writing: make(chan struct{}), released: make(chan struct{})}
	request := httptest.NewRequest("POST", "/api/v1/workspaces/"+b.session.WorkspaceID+"/swarm/swarms", nil)
	request.Body = body
	request.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(writer, request) }()
	select {
	case <-writer.writing:
	case <-time.After(time.Second):
		t.Fatal("actual auth rejection writer not entered")
	}
	if e := f.runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	<-done
	if body.closed.Load() != 0 {
		t.Fatal("authentication-rejected original body closed", body.closed.Load())
	}
	closed := &swarmUnreadBody{}
	request = httptest.NewRequest("POST", "/api/v1/workspaces/"+b.session.WorkspaceID+"/swarm/swarms", nil)
	request.Body = closed
	request.Header.Set("Authorization", "Bearer "+b.token)
	out := httptest.NewRecorder()
	f.handler.ServeHTTP(out, request)
	if out.Code != 503 || closed.closed.Load() != 0 {
		t.Fatal(out.Code, closed.closed.Load())
	}
}
func TestSwarmHostValidationMarkerAndForeignStateRejected(t *testing.T) {
	f := newSwarmHostFixture(t)
	b := f.base
	foreign, e := state.Open(b.ctx, filepath.Join(t.TempDir(), "foreign.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	o := f.options
	o.Repository = swarmrepo.New(foreign)
	if _, e := composeSwarm(b.ctx, b.store, b.tokens, b.policy, b.manager, f.providers, b.bus, o); e == nil {
		t.Fatal("accepted foreign neutral repository")
	}
	marker := filepath.Join(f.runtime.dir, "OTTO_MIGRATION_VALIDATION_ONLY")
	if e = os.WriteFile(marker, []byte("private marker fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	defer os.Remove(marker)
	if _, e := composeSwarm(b.ctx, b.store, b.tokens, b.policy, b.manager, f.providers, b.bus, f.options); e == nil || !strings.Contains(e.Error(), "validation-only") {
		t.Fatal(e)
	}
	if e := f.runtime.Recover(b.ctx); e == nil || f.runtime.recovered {
		t.Fatal("recovery crossed profile marker", e)
	}
}
