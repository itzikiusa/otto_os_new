package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/events"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/skillrepo"
	"otto/internal/skillreview"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

func privateSkillsHost(t *testing.T) (*reviewHostFixture, *skillreview.Runtime, *skillsHTTPRuntime, skillsHTTPHostOptions) {
	t.Helper()
	f := newReviewHostFixture(t)
	ctx := context.Background()
	resolver, e := providerresolve.New(f.store, f.providers)
	if e != nil {
		t.Fatal(e)
	}
	runtime, e := skillreview.NewRuntime(ctx, skillreview.RuntimeOptions{Store: f.store, Reviews: skillrepo.NewReviews(f.store), Workspaces: workspaces.New(f.store), Roles: access.NewRoleChecker(f.store), Manager: f.manager, Turns: f.options.Database.assistant.turns, Orchestrator: f.options.Database.orchestrator.orchestrator, Registry: f.providers, Resolver: resolver, Library: f.options.Library, Trust: sessionmanager.NewTrustStore(f.opts.Home), Events: f.bus, Home: f.opts.Home, TempDir: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := runtime.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	o := skillsHTTPHostOptions{Review: runtime, Golden: skillrepo.NewGoldenTasks(f.store), Matrices: skillrepo.NewMatrices(f.store), Evals: skillrepo.NewEvals(f.store)}
	h, e := composeSkillsHTTP(ctx, f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := h.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	return f, runtime, h, o
}
func TestSkillsHostActualSharedOwnersAvailableRoutesAndBorrowedClose(t *testing.T) {
	f, review, owner, _ := privateSkillsHost(t)
	handler := dispatchSkillsHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), owner)
	if len(owner.handler.ActiveBindings()) != 14 {
		t.Fatal("concrete source method count")
	}
	path := "/api/v1/workspaces/" + f.session.WorkspaceID + "/golden-tasks"
	status(t, usageHostRequest(handler, "GET", path, "", ""), 401)
	status(t, usageHostRequest(handler, "POST", path, `{"name":" private ","prompt":"never execute"}`, f.token), 200)
	status(t, usageHostRequest(handler, "GET", path, "", f.token), 200)
	status(t, usageHostRequest(handler, "GET", "/api/v1/skill-evaluations/pending", "", f.token), 418)
	status(t, usageHostRequest(handler, "POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/eval-matrices", "{}", f.token), 405)
	status(t, usageHostRequest(handler, "GET", "/api/v1/workspaces/scratch/skill-reviews", "", ""), 401)
	w := usageHostRequest(handler, "POST", "/api/v1/workspaces/%73cratch/skill-reviews", "{", f.token)
	status(t, w, 404)
	if w.Body.Len() != 0 {
		t.Fatal("scratch guard source empty404", w.Body.String())
	}
	if e := owner.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	status(t, usageHostRequest(handler, "HEAD", path, "", f.token), 503)
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = review.List(context.Background(), a.EffectiveUser, f.session.WorkspaceID); e != nil {
		t.Fatal("HTTP helper closed borrowed ReviewRuntime", e)
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("HTTP helper closed borrowed Store", e)
	}
}
func TestSkillsHostCloseDeadlineRetainsOriginalIOJoin(t *testing.T) {
	f, review, owner, _ := privateSkillsHost(t)
	body := &automationBlockedBody{entered: make(chan struct{}), closed: make(chan struct{}), release: make(chan struct{}), readDone: make(chan struct{})}
	r := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/golden-tasks", body)
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", "application/json")
	handled := make(chan struct{})
	go func() { defer close(handled); owner.ServeHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		close(body.release)
		t.Fatal("original body not admitted")
	}
	c, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- owner.Close(c) }()
	select {
	case <-body.closed:
	case <-time.After(time.Second):
		close(body.release)
		t.Fatal("original body not interrupted")
	}
	if e := <-done; !errors.Is(e, context.DeadlineExceeded) {
		close(body.release)
		t.Fatal("Close returned before owned callback join", e)
	}
	if e := f.store.Reader.Ping(); e != nil {
		close(body.release)
		t.Fatal(e)
	}
	close(body.release)
	if e := owner.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	<-handled
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = review.List(context.Background(), a.EffectiveUser, f.session.WorkspaceID); e != nil {
		t.Fatal("borrowed runtime was shut down", e)
	}
}
func TestSkillsHostCloseInterruptsOriginalWriterAndFencesLateBody(t *testing.T) {
	f, _, owner, _ := privateSkillsHost(t)
	writer := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
	r := httptest.NewRequest("GET", "/api/v1/workspaces/"+f.session.WorkspaceID+"/golden-tasks", nil)
	r.Header.Set("Authorization", "Bearer "+f.token)
	handled := make(chan struct{})
	go func() { defer close(handled); owner.ServeHTTP(writer, r) }()
	defer func() { writer.SetWriteDeadline(time.Now()); <-handled }()
	select {
	case <-writer.entered:
	case <-time.After(time.Second):
		t.Fatal("original write not entered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := owner.Close(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case <-handled:
	default:
		t.Fatal("response writer outlived successful join")
	}
	late := &automationUntouchedBody{}
	r = httptest.NewRequest("POST", "/api/v1/workspaces/private/golden-tasks", late)
	w := httptest.NewRecorder()
	owner.ServeHTTP(w, r)
	status(t, w, 503)
	if late.reads != 0 || late.closes != 0 {
		t.Fatal("late rejected IO acquired", late)
	}
}

func TestSkillsHostRejectsForeignBusRepositoriesAndValidationProfile(t *testing.T) {
	f, _, _, o := privateSkillsHost(t)
	ctx := context.Background()
	foreign, e := state.Open(ctx, filepath.Join(t.TempDir(), "foreign.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	for _, alter := range []func(*skillsHTTPHostOptions){func(v *skillsHTTPHostOptions) { v.Review = nil }, func(v *skillsHTTPHostOptions) { v.Golden = skillrepo.NewGoldenTasks(foreign) }, func(v *skillsHTTPHostOptions) { v.Matrices = skillrepo.NewMatrices(foreign) }, func(v *skillsHTTPHostOptions) { v.Evals = skillrepo.NewEvals(foreign) }} {
		copy := o
		alter(&copy)
		if r, e := composeSkillsHTTP(ctx, f.store, f.tokens, f.policy, f.bus, copy); e == nil || r != nil {
			t.Fatal("foreign/missing authority accepted", e)
		}
	}
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	if r, e := composeSkillsHTTP(ctx, f.store, f.tokens, f.policy, bus, o); e == nil || r != nil {
		t.Fatal("foreign bus accepted", e)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if r, e := composeSkillsHTTP(canceled, f.store, f.tokens, f.policy, f.bus, o); !errors.Is(e, context.Canceled) || r != nil {
		t.Fatal("canceled constructor", e)
	}
	dir, e := ownedStateDirectory(ctx, f.store)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := composeSkillsHTTP(ctx, f.store, f.tokens, f.policy, f.bus, o); e == nil || r != nil {
		t.Fatal("validation-only snapshot admitted", e)
	}
}
