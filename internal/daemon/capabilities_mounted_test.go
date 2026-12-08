package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"testing"
)

func capabilityActualAppFixture(t *testing.T, runners ...meta.Runner) (*bootFixture, string) {
	t.Helper()
	ctx := context.Background()
	s, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	o := privateFixtureBootOptions(t)
	o.Secrets = secrets.NewFileStore(t.TempDir())
	o.apiOrigin = "http://127.0.0.1:65535"
	home, _ := o.Home()
	o.Environment = []string{"HOME=" + home, "PATH=" + t.TempDir()}
	o.CapabilityRunner = &capabilityFakeRunner{}
	if len(runners) > 0 {
		o.CapabilityRunner = runners[0]
	}
	app, e := newApplication(ctx, s, o)
	if e != nil {
		s.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() { app.Close(); s.Close() })
	f := &bootFixture{app, s, o}
	_, token := seedAccount(t, f, "caps-actual-root", true)
	return f, token
}
func TestCapabilityMountedActualSharedRuntime(t *testing.T) {
	t.Parallel()
	f, token := capabilityActualAppFixture(t)
	ctx := context.Background()
	const password = "hunter2-smtp-pass"
	const bearer = "sk9f8e7d6c5b4a3f2e1d0c9b8a7"
	const email = "alice.leak@example.com"
	const secretToken = "detailtok-5a4b3c2d1e0f"
	if e := settings.New(f.store).Put(ctx, "mailer", json.RawMessage(`{"smtp":{"host":"smtp.example.com","password":"`+password+`"}}`)); e != nil {
		t.Fatal(e)
	}
	if e := settings.New(f.store).Put(ctx, "webhook_auth", json.RawMessage(`"Bearer `+bearer+`"`)); e != nil {
		t.Fatal(e)
	}
	target := email
	detail := json.RawMessage(`{"token":"` + secretToken + `","note":"kept"}`)
	if _, e := audit.New(f.store).Insert(ctx, audit.NewAuditEntry{Action: "user.invite", Target: &target, Detail: &detail}); e != nil {
		t.Fatal(e)
	}
	r := call(t, f.app.handler, "GET", "/api/v1/support-bundle", "", token, nil)
	status(t, r, 200)
	for _, secret := range []string{password, bearer, email, secretToken} {
		if strings.Contains(r.Body.String(), secret) {
			t.Fatal("actualApp secret leak")
		}
	}
	var bundle supportBundle
	if e := json.Unmarshal(r.Body.Bytes(), &bundle); e != nil {
		t.Fatal(e)
	}
	if bundle.OrphanedWorkflowRunsSwept != f.app.workflows.service.OrphanedRunsSwept() || bundle.RedactionHits < 4 || bundle.MigrationLevel <= 0 || len(bundle.Capabilities) != 8 {
		t.Fatal(bundle)
	}
	r = call(t, f.app.handler, "GET", "/api/v1/capabilities", "", token, nil)
	status(t, r, 200)
	var caps []moduleCapability
	if e := json.Unmarshal(r.Body.Bytes(), &caps); e != nil || len(caps) != 8 {
		t.Fatal(caps, e)
	}
	h := call(t, f.app.handler, "HEAD", "/api/v1/capabilities", "", token, nil)
	status(t, h, 200)
	if h.Body.Len() != 0 || h.Header().Get("Content-Length") != r.Header().Get("Content-Length") {
		t.Fatal("HEAD")
	}
	_, member := seedAccount(t, f, "caps-actual-member", false)
	status(t, call(t, f.app.handler, "GET", "/api/v1/support-bundle", "", member, nil), 403)
	status(t, call(t, f.app.handler, "PURGE", "/api/v1/support-bundle", `{`, token, nil), 405)
	f.app.Close()
	status(t, call(t, f.app.handler, "GET", "/api/v1/capabilities", "", token, nil), 503)
}

type capabilityBlockingRunner struct {
	once    sync.Once
	entered chan struct{}
}

func (r *capabilityBlockingRunner) Run(ctx context.Context, _ string, _ []string, _ bool) ([]byte, error) {
	r.once.Do(func() { close(r.entered) })
	<-ctx.Done()
	return nil, ctx.Err()
}
func TestCapabilityMountedCloseJoinsSourceProbeAndOriginalBody(t *testing.T) {
	t.Parallel()
	probe := &capabilityBlockingRunner{entered: make(chan struct{})}
	f, token := capabilityActualAppFixture(t, probe)
	b := &ingressHeldCloseBody{entered: make(chan struct{}), closing: make(chan struct{}), readReleased: make(chan struct{}), closeReleased: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(b.closeReleased) }) }
	defer release()
	r := httptest.NewRequest("GET", "/api/v1/capabilities", nil)
	r.Host = "localhost"
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Authorization", "Bearer "+token)
	r.Body = b
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(httptest.NewRecorder(), r) }()
	ingressWait(t, probe.entered, "actual source capability probe")
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	ingressWait(t, b.closing, "capability original body callback")
	select {
	case <-closed:
		t.Fatal("Close returned before original IO callback joined")
	default:
	}
	if _, e := state.MaintenanceStats(context.Background(), f.store); e != nil {
		t.Fatal("capability borrowed Store released", e)
	}
	release()
	ingressWait(t, closed, "capability app shutdown")
	ingressWait(t, handled, "capability original IO retirement")
	status(t, call(t, f.app.handler, "GET", "/api/v1/support-bundle", "", token, nil), 503)
}

func TestCapabilityMountedReportsActualSuccessfulOrphanCAS(t *testing.T) {
	t.Parallel()
	f, token := capabilityActualAppFixture(t)
	ctx := context.Background()
	actor, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(f.store).Create(ctx, "Capability orphan private", t.TempDir(), actor.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	wf, e := f.app.workflows.store.Create(ctx, ws.ID, "Private orphan proof", "", "", workflows.Graph{Nodes: []workflows.Node{}, Edges: []workflows.Edge{}}, actor.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	run, e := f.app.workflows.store.CreateRun(ctx, wf.ID, ws.ID, json.RawMessage(`{}`), nil)
	if e != nil {
		t.Fatal(e)
	}
	service := f.app.workflows.service
	before := service.OrphanedRunsSwept()
	first := service.SweepOrphanedRuns(ctx, nil)
	if _, ok := first[run.ID]; !ok || service.OrphanedRunsSwept() != before {
		t.Fatal("first pass must only suspect")
	}
	service.SweepOrphanedRuns(ctx, first)
	after := service.OrphanedRunsSwept()
	if after != before+1 {
		t.Fatal("no actual successful CAS count", before, after)
	}
	row, e := f.app.workflows.store.GetRun(ctx, run.ID)
	if e != nil || row.Status != workflows.RunError || row.FinishedAt == nil {
		t.Fatal(row, e)
	}
	r := call(t, f.app.handler, "GET", "/api/v1/support-bundle", "", token, nil)
	status(t, r, 200)
	var bundle supportBundle
	if e = json.Unmarshal(r.Body.Bytes(), &bundle); e != nil || bundle.OrphanedWorkflowRunsSwept != after {
		t.Fatal(bundle, e)
	}
	service.SweepOrphanedRuns(ctx, first)
	if service.OrphanedRunsSwept() != after {
		t.Fatal("terminal run counted twice")
	}
}
