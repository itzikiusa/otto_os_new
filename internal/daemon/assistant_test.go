package daemon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/personalagentsrepo"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/sessiontranscript"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type assistantHostFixture struct {
	base    *automationHostFixture
	options assistantHostOptions
	runtime *assistantRuntime
	handler http.Handler
}

func newAssistantHostFixture(t *testing.T) *assistantHostFixture {
	t.Helper()
	f := newAutomationHostFixture(t)
	b := f.base
	data, e := ownedStateDirectory(b.ctx, b.store)
	if e != nil {
		t.Fatal(e)
	}
	home := b.opts.Home
	t.Logf("private no-process assistant host test_pid=%d started_utc=%s HOME=%q DataDir=%q", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano), home, data)
	absent := filepath.Join(home, "never-execute-any-provider")
	lookup := func(key string) (string, bool) {
		switch key {
		case "HOME", "USERPROFILE":
			return home, true
		case "SHELL", "CLAUDE_BIN":
			return absent, true
		case "PATH":
			return "", true
		}
		return "", false
	}
	overrides := map[string]meta.ProviderOverride{}
	for _, name := range []string{"claude", "codex", "agy", "shell"} {
		overrides[name] = meta.ProviderOverride{Cmd: absent, Args: []string{}, ResumeArgs: []string{}}
	}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: lookup, ResolvesOnPath: func(string) bool { return false }})
	// Automation lends only its concrete delivery/notices. Its inert scheduled
	// services remain separate borrowers; Assistant and the actual shared Turns
	// below use one safety-fenced manager. No old turn/manager work is retained.
	if _, e = b.manager.ShutdownAll(context.Background()); e != nil {
		t.Fatal(e)
	}
	manager := sessionmanager.New(sessionsrepo.New(b.store), b.bus, registry, sessionmanager.Options{Home: home, DataDir: data, Isolated: true, IngestBase: "http://127.0.0.1:0", PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		panic("no-process fixture reached native creation")
	})})
	t.Cleanup(func() { manager.ShutdownAll(context.Background()) })
	if e = b.options.Database.assistant.turns.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	turns := agentrun.NewService(manager)
	t.Cleanup(func() { turns.Close(context.Background()) })
	database := &databaseRuntime{assistant: &databaseAssistantRuntime{turns: turns}, orchestrator: b.options.Database.orchestrator}
	contexts, e := contextengine.New(contextengine.Options{Library: b.options.Library, ContextRoot: filepath.Join(home, "contexts"), Env: lookup})
	if e != nil {
		t.Fatal(e)
	}
	resolver, e := sessiontranscript.New(sessiontranscript.Options{Manager: manager, Sessions: sessionsrepo.New(b.store), Roots: transcript.RootsEnv{Explicit: filepath.Join(home, "claude") + ":" + filepath.Join(home, "codex"), Isolated: true}})
	if e != nil {
		t.Fatal(e)
	}
	policy, e := agentpolicy.New(agentpolicy.Options{Store: b.store, Events: b.bus, BootID: "private-assistant-host-boot"})
	if e != nil {
		t.Fatal(e)
	}
	o := assistantHostOptions{Home: home, BootID: "private-assistant-host-boot", Memory: b.options.Proof.memory, Automation: f.runtime, Database: database, Policy: policy, Contexts: contexts, Transcripts: resolver, LookupEnv: lookup, Isolated: true}
	r, e := composeAssistant(b.ctx, b.store, b.tokens, b.policy, manager, b.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := r.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	h := dispatchAssistant(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	return &assistantHostFixture{f, o, r, h}
}
func TestAssistantHostConcreteBothFamiliesAndBorrowedLifetime(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	if f.runtime.started || f.runtime.assistant == nil || f.runtime.engine == nil || f.runtime.assistant.Engine() != f.runtime.engine {
		t.Fatal("inert actual shared runtime")
	}
	for _, path := range []string{"/api/v1/assistant/threads", "/api/v1/workspaces/" + b.session.WorkspaceID + "/personal-agents"} {
		w := usageHostRequest(f.handler, "GET", path, "", "")
		status(t, w, 401)
		w = usageHostRequest(f.handler, "GET", path, "", b.token)
		status(t, w, 200)
	}
	w := usageHostRequest(f.handler, "POST", "/api/v1/assistant/threads", `{"title":"private owned thread"}`, b.token)
	status(t, w, 200)
	w = usageHostRequest(f.handler, "POST", "/api/v1/workspaces/"+b.session.WorkspaceID+"/personal-agents", `{"name":"private agent","prompt":"never run","enabled":false}`, b.token)
	status(t, w, 200)
	if w = usageHostRequest(f.handler, "GET", "/api/v1/not-assistant", "", b.token); w.Code != 418 {
		t.Fatal(w.Code)
	}
	if e := f.runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	status(t, usageHostRequest(f.handler, "GET", "/api/v1/assistant/threads", "", b.token), 503)
	if !f.options.Memory.available(b.store) || !f.options.Automation.delivery.UsesStore(b.store) {
		t.Fatal("closed borrowed owner")
	}
	if e := b.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal(e)
	}
}
func TestAssistantHostActualViewHEADAndCredentialRejectionBodiesUntouched(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	viewer, e := identity.New(b.store).Create(b.ctx, "assistant-host-viewer", "private", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = b.policy.grants.SetGrants(b.ctx, viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	token, e := b.tokens.Issue(b.ctx, viewer.ID)
	if e != nil {
		t.Fatal(e)
	}
	status(t, usageHostRequest(f.handler, "GET", "/api/v1/assistant/threads", "", token), 200)
	w := usageHostRequest(f.handler, "HEAD", "/api/v1/assistant/threads", "", token)
	if w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	body := &automationUntouchedBody{}
	request := httptest.NewRequest("POST", "/api/v1/assistant/threads", body)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	f.handler.ServeHTTP(w, request)
	status(t, w, 403)
	if body.reads != 0 || body.closes != 0 {
		t.Fatal(body)
	}
	if e = f.runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if body.reads != 0 || body.closes != 0 {
		t.Fatal("rejected body retained", body)
	}
}
func TestAssistantHostCloseInterruptsOriginalReadAndJoinsCallback(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	flag := &atomic.Bool{}
	body := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: flag}
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(body.mayReturn) }) })
	request := httptest.NewRequest("POST", "/api/v1/assistant/threads", body)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+b.token)
	writer := &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: flag, wrote: make(chan struct{})}
	done := make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(writer, request) }()
	select {
	case <-body.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("read not entered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if e := f.runtime.Close(ctx); e != context.DeadlineExceeded {
		t.Fatal("close must report unfinished original-body callback", e)
	}
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("original Close not started")
	}
	if !flag.Load() || body.beforeDeadline.Load() {
		t.Fatal("deadline before original Close")
	}
	select {
	case <-done:
		t.Fatal("handler escaped original Close join")
	default:
	}
	release.Do(func() { close(body.mayReturn) })
	if e := f.runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler not joined")
	}
}
func TestAssistantHostExplicitRecoveryBeforeSchedulersAndMarkerFence(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	repo := personalagentsrepo.New(b.store)
	agent, e := repo.Create(b.ctx, personalagentsrepo.NewPersonalAgentDefaults(b.session.WorkspaceID, "private recovery"))
	if e != nil {
		t.Fatal(e)
	}
	run, e := repo.CreateRun(b.ctx, personalagentsrepo.NewAgentRun{AgentID: agent.ID, WorkspaceID: b.session.WorkspaceID, Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.runtime.Start(b.ctx); e != nil {
		t.Fatal(e)
	}
	row, e := repo.GetRun(b.ctx, run.ID)
	if e != nil || row.Status != "error" || row.Error == nil || *row.Error != "interrupted by daemon restart" {
		t.Fatal(row, e)
	}
	if e = f.runtime.Start(b.ctx); e != nil {
		t.Fatal(e)
	}
	if e = f.runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e = f.runtime.Start(b.ctx); e == nil {
		t.Fatal("closed runtime restarted")
	}
	// Recheck the actual marker on activation, not only on construction.
	f2 := newAssistantHostFixture(t)
	dir, e := ownedStateDirectory(f2.base.base.ctx, f2.base.base.store)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = f2.runtime.Start(f2.base.base.ctx); e == nil {
		t.Fatal("validation copy activated")
	}
}

type assistantBlockedWriter struct {
	*httptest.ResponseRecorder
	entered, unblock chan struct{}
	enter, release   sync.Once
}

func (w *assistantBlockedWriter) Write(b []byte) (int, error) {
	w.enter.Do(func() { close(w.entered) })
	<-w.unblock
	return 0, io.ErrClosedPipe
}
func (w *assistantBlockedWriter) SetWriteDeadline(time.Time) error {
	w.release.Do(func() { close(w.unblock) })
	return nil
}
func TestAssistantHostCloseInterruptsAcceptedBlockedResponse(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	writer := &assistantBlockedWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), unblock: make(chan struct{})}
	t.Cleanup(func() { writer.SetWriteDeadline(time.Now()) })
	request := httptest.NewRequest("GET", "/api/v1/assistant/threads", nil)
	request.Header.Set("Authorization", "Bearer "+b.token)
	done := make(chan struct{})
	go func() { defer close(done); f.handler.ServeHTTP(writer, request) }()
	select {
	case <-writer.entered:
	case <-time.After(time.Second):
		t.Fatal("response write not entered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := f.runtime.Close(ctx); e != nil {
		t.Fatal("accepted response write not interrupted/joined", e)
	}
	select {
	case <-done:
	default:
		t.Fatal("accepted writer escaped join")
	}
}

func TestAssistantHostConstructorRejectsMissingCapabilitiesAndValidationCopy(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	for _, change := range []func(*assistantHostOptions){func(o *assistantHostOptions) { o.Memory = nil }, func(o *assistantHostOptions) { o.Automation = nil }, func(o *assistantHostOptions) { o.Policy = nil }, func(o *assistantHostOptions) { o.Transcripts = nil }, func(o *assistantHostOptions) { o.Contexts = nil }, func(o *assistantHostOptions) { o.Home = "relative" }, func(o *assistantHostOptions) { o.LookupEnv = nil }, func(o *assistantHostOptions) { o.BootID = "" }} {
		o := f.options
		change(&o)
		if r, e := composeAssistant(b.ctx, b.store, b.tokens, b.policy, f.runtime.assistant.Manager(), b.bus, o); e == nil {
			r.Close(context.Background())
			t.Fatal("missing capability accepted")
		}
	}
	dir, e := ownedStateDirectory(b.ctx, b.store)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := composeAssistant(b.ctx, b.store, b.tokens, b.policy, f.runtime.assistant.Manager(), b.bus, f.options); e == nil {
		r.Close(context.Background())
		t.Fatal("validation copy composed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := composeAssistant(ctx, b.store, b.tokens, b.policy, f.runtime.assistant.Manager(), b.bus, f.options); e != context.Canceled {
		if r != nil {
			r.Close(context.Background())
		}
		t.Fatal("canceled parent", e)
	}
}

func TestAssistantHostCloseCancelsAndJoinsActualQueuedStartupRecovery(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	// Finish the real Memory warmup before attributing a writer waiter to this
	// exact startup. Other borrowed constructors remain inert in this fixture.
	<-f.options.Memory.warmed
	b.store.Writer.SetMaxOpenConns(1)
	held, e := b.store.Writer.Conn(b.ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer held.Close()
	before := b.store.Writer.Stats().WaitCount
	started := make(chan error, 1)
	go func() { started <- f.runtime.Start(b.ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for b.store.Writer.Stats().WaitCount == before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if b.store.Writer.Stats().WaitCount == before {
		t.Fatal("source recovery did not reach actual queued Writer")
	}
	if e = f.runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-started:
		if e != context.Canceled {
			t.Fatal("startup cancellation", e)
		}
	case <-time.After(time.Second):
		t.Fatal("startup not joined")
	}
	if f.runtime.started {
		t.Fatal("canceled recovery activated schedulers")
	}
}

func assistantRecoverySeed(t *testing.T, f *assistantHostFixture) (*personalagentsrepo.Repo, string, string) {
	t.Helper()
	b := f.base.base
	repo := personalagentsrepo.New(b.store)
	agent, err := repo.Create(b.ctx, personalagentsrepo.NewPersonalAgentDefaults(b.session.WorkspaceID, "private phase recovery"))
	if err != nil {
		t.Fatal(err)
	}
	run, err := repo.CreateRun(b.ctx, personalagentsrepo.NewAgentRun{AgentID: agent.ID, WorkspaceID: b.session.WorkspaceID, Trigger: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	return repo, agent.ID, run.ID
}
func TestAssistantHostRecoverOnlyIsSerializedIdempotentAndStartDoesNotReapFreshWork(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	repo, agent, oldID := assistantRecoverySeed(t, f)
	if err := f.runtime.Recover(b.ctx); err != nil {
		t.Fatal(err)
	}
	old, err := repo.GetRun(b.ctx, oldID)
	if err != nil || old.Status != "error" || old.Error == nil || *old.Error != "interrupted by daemon restart" {
		t.Fatal(old, err)
	}
	if f.runtime.started || !f.runtime.recovered {
		t.Fatal("recovery activated producers or did not complete")
	}
	fresh, err := repo.CreateRun(b.ctx, personalagentsrepo.NewAgentRun{AgentID: agent, WorkspaceID: b.session.WorkspaceID, Trigger: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- f.runtime.Recover(b.ctx) }()
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	row, err := repo.GetRun(b.ctx, fresh.ID)
	if err != nil || row.Status != "running" {
		t.Fatal("idempotent recovery reaped new work", row, err)
	}
	if f.runtime.started {
		t.Fatal("Recover activated producers")
	}
	if err = f.runtime.Start(b.ctx); err != nil {
		t.Fatal(err)
	}
	row, err = repo.GetRun(b.ctx, fresh.ID)
	if err != nil || row.Status != "running" {
		t.Fatal("Start repeated recovery after explicit phase", row, err)
	}
	if !f.runtime.started {
		t.Fatal("explicit Start did not activate")
	}
	if err = f.runtime.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err = f.runtime.Recover(b.ctx); err == nil {
		t.Fatal("closed recovery accepted")
	}
}
func TestAssistantHostRecoverWarnsSQLFailureOnceWithoutActivation(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	repo, _, id := assistantRecoverySeed(t, f)
	if _, err := b.store.Writer.Exec(`CREATE TRIGGER private_reap_failure BEFORE UPDATE ON personal_agent_runs BEGIN SELECT RAISE(ABORT,'private reap failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := f.runtime.Recover(b.ctx); err != nil {
		t.Fatal("source recovery SQL failure must be nonfatal", err)
	}
	if f.runtime.started || !f.runtime.recovered {
		t.Fatal("warned recovery must complete without producers")
	}
	if _, err := b.store.Writer.Exec(`DROP TRIGGER private_reap_failure`); err != nil {
		t.Fatal(err)
	}
	if err := f.runtime.Recover(b.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.runtime.Start(b.ctx); err != nil {
		t.Fatal(err)
	}
	row, err := repo.GetRun(b.ctx, id)
	if err != nil || row.Status != "running" {
		t.Fatal("warning completion retried scan after producer boundary", row, err)
	}
}
func TestAssistantHostRecoverCancellationAndMarkerDoNotMarkCompleted(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	repo, _, id := assistantRecoverySeed(t, f)
	ctx, cancel := context.WithCancel(b.ctx)
	cancel()
	if err := f.runtime.Recover(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if f.runtime.recovered || f.runtime.started {
		t.Fatal("canceled recovery completed or activated")
	}
	row, err := repo.GetRun(b.ctx, id)
	if err != nil || row.Status != "running" {
		t.Fatal(row, err)
	}
	if err = f.runtime.Recover(b.ctx); err != nil {
		t.Fatal(err)
	}
	if !f.runtime.recovered || f.runtime.started {
		t.Fatal("valid recovery did not remain inert")
	}
	if err = os.WriteFile(filepath.Join(f.runtime.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = f.runtime.Recover(b.ctx); err == nil {
		t.Fatal("idempotent recovery bypassed fresh marker")
	}
	if err = f.runtime.Start(b.ctx); err == nil {
		t.Fatal("recovered activation bypassed fresh marker")
	}
}
func TestAssistantHostCloseCancelsAndJoinsExplicitRecoveryWriter(t *testing.T) {
	f := newAssistantHostFixture(t)
	b := f.base.base
	<-f.options.Memory.warmed
	b.store.Writer.SetMaxOpenConns(1)
	held, err := b.store.Writer.Conn(b.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	before := b.store.Writer.Stats().WaitCount
	recovered := make(chan error, 1)
	go func() { recovered <- f.runtime.Recover(b.ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for b.store.Writer.Stats().WaitCount == before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if b.store.Writer.Stats().WaitCount == before {
		t.Fatal("explicit recovery did not enter actual writer wait")
	}
	if f.runtime.startup.TryLock() {
		f.runtime.startup.Unlock()
		t.Fatal("recovery did not share startup serialization")
	}
	if err = f.runtime.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-recovered:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("recovery not joined")
	}
	if f.runtime.recovered || f.runtime.started {
		t.Fatal("canceled blocked recovery completed or activated")
	}
}
