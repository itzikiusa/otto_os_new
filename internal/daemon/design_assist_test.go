package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/designassist"
	"otto/internal/improve"
	"otto/internal/memory"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/sourcetemp"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func privateDesignAssistHost(t *testing.T) (*designHallHostFixture, *sessionmanager.Manager, *meta.Registry, designAssistHostOptions) {
	t.Helper()
	f := newDesignHallHostFixture(t)
	ctx := context.Background()
	base := f.compose(t, ctx)
	home := t.TempDir()
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: home, DataDir: t.TempDir(), IngestBase: "http://127.0.0.1:1", Isolated: true})
	t.Cleanup(func() { manager.ShutdownAll(ctx) })
	runs := agentrun.NewService(manager)
	runs.Close(ctx)
	resolver, e := providerresolve.New(f.store, providers)
	if e != nil {
		t.Fatal(e)
	}
	mem, e := memory.New(f.store)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(mem.Close)
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "absent-agent"), Home: home, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close()
	producer, e := improve.NewRealProposalProducer(orchestrator.NewOrchestrator(runner))
	if e != nil {
		t.Fatal(e)
	}
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: f.store, Events: f.bus, Home: home, LibraryRoot: t.TempDir(), Producer: producer})
	if e != nil {
		t.Fatal(e)
	}
	engine, e := improve.NewEngine(ctx, improve.EngineOptions{Feedback: feedback})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { engine.Close(ctx) })
	roots := sourcetemp.Roots{Standard: t.TempDir(), UTF8: t.TempDir()}
	return f, manager, providers, designAssistHostOptions{Design: base, Runs: runs, Product: productrepo.New(f.store), Improve: engine, Memory: mem, Roles: access.NewRoleChecker(f.store), Workspaces: workspaces.New(f.store), Resolver: resolver, Trust: sessionmanager.NewTrustStore(home), Home: home, Temps: &roots}
}
func TestDesignAssistHostActualSharedAuthorityAndClosedRunner(t *testing.T) {
	f, manager, providers, o := privateDesignAssistHost(t)
	r, e := composeDesignAssist(context.Background(), f.store, f.bus, manager, providers, o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	id := f.create(t, o.Design)
	h := dispatchDesignAssist(http.NotFoundHandler(), r)
	response := call(t, h, "POST", "/api/v1/design/artifacts/"+id+"/assist", `{"prompt":"Refine","provider":"claude"}`, f.token, nil)
	status(t, response, 202)
	var turn designassist.Turn
	if e = json.Unmarshal(response.Body.Bytes(), &turn); e != nil || turn.Status != "failed" || turn.Error == nil || !strings.Contains(*turn.Error, "closed") {
		t.Fatal(turn, e)
	}
	if !r.runtime.UsesDesign(o.Design.service) {
		t.Fatal("replaced selected Design")
	}
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, h, "GET", "/api/v1/design/artifacts/"+id+"/assist", "", f.token, nil), 503)
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, o.Design, "GET", "/api/v1/design/artifacts/"+id, "", f.token, nil), 200)
	bad := o
	bad.Home = o.Home + "/other"
	if owner, e := composeDesignAssist(context.Background(), f.store, f.bus, manager, providers, bad); owner != nil || e == nil {
		t.Fatal(owner, e)
	}
}

// A blocked actual request body must be canceled and joined before the host's
// Close returns; shutdown may not merely cancel a context and abandon extraction.
type designAssistHeldBody struct {
	started, release, closed chan struct{}
	once                     sync.Once
}

func (b *designAssistHeldBody) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	<-b.release
	return 0, context.Canceled
}
func (b *designAssistHeldBody) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}
func TestDesignAssistHostCloseJoinsBodyBeforeBorrowedDependencies(t *testing.T) {
	f, manager, providers, o := privateDesignAssistHost(t)
	r, e := composeDesignAssist(context.Background(), f.store, f.bus, manager, providers, o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	id := f.create(t, o.Design)
	body := &designAssistHeldBody{started: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
	defer close(body.release)
	req := f.request("POST", "/api/v1/design/artifacts/"+id+"/assist", "")
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	completed := make(chan struct{})
	go func() { defer close(completed); r.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("body not admitted")
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- r.Close(context.Background()) }()
	select {
	case <-body.closed:
	case <-time.After(time.Second):
		t.Fatal("body cancellation not delivered")
	}
	select {
	case e := <-closeDone:
		t.Fatal("Close escaped blocked extractor", e)
	case <-time.After(20 * time.Millisecond):
	}
	body.release <- struct{}{}
	select {
	case e := <-closeDone:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not join")
	}
	<-completed
}

func TestDesignAssistHostBindExistingOwnerClosesBeforeBorrowers(t *testing.T) {
	f, manager, providers, o := privateDesignAssistHost(t)
	r, e := composeDesignAssist(context.Background(), f.store, f.bus, manager, providers, o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	if e = bindDesignAssist(o.Design, r); e != nil {
		t.Fatal(e)
	}
	id := f.create(t, o.Design)
	status(t, call(t, dispatchDesignHall(http.NotFoundHandler(), o.Design), "GET", "/api/v1/design/artifacts/"+id+"/assist", "", f.token, nil), 200)
	body := &designAssistHeldBody{started: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
	defer close(body.release)
	req := f.request("POST", "/api/v1/design/artifacts/"+id+"/assist", "")
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	requestDone := make(chan struct{})
	go func() { defer close(requestDone); o.Design.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("bound body not admitted")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- o.Design.Close() }()
	select {
	case <-body.closed:
	case <-time.After(time.Second):
		t.Fatal("outer body not canceled")
	}
	select {
	case e := <-stopped:
		t.Fatal("existing owner abandoned extractor", e)
	case <-time.After(20 * time.Millisecond):
	}
	body.release <- struct{}{}
	select {
	case e := <-stopped:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("existing owner did not join")
	}
	<-requestDone
	if r.ctx.Err() == nil {
		t.Fatal("existing owner did not close assist child")
	}
	status(t, call(t, o.Design, "GET", "/api/v1/design/artifacts/"+id+"/assist", "", f.token, nil), 503)
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	if e = bindDesignAssist(o.Design, r); e == nil {
		t.Fatal("closed owner rebound")
	}
}
