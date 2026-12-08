package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/runwithotto"
	"otto/internal/workgraph"
)

type runHostFixture struct {
	base    *automationHostFixture
	owner   *runRuntime
	options runHostOptions
	handler http.Handler
}

func newRunHostFixture(t *testing.T) *runHostFixture {
	t.Helper()
	a := newAutomationHostFixture(t)
	f := a.base
	graph := workgraph.New(workgraph.NewRepo(f.store), f.bus)
	o := runHostOptions{Database: f.options.Database, Proof: f.options.Proof, Issues: f.options.Issues, Usage: f.options.Usage, Review: f.owner, Automation: a.runtime, Graph: graph, Secrets: f.options.Secrets, Transports: a.runtime.transports, GitOptions: f.options.GitOptions}
	r, e := composeRunWithOtto(f.ctx, f.store, f.tokens, f.policy, f.manager, f.providers, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	h := dispatchRunWithOtto(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	return &runHostFixture{a, r, o, h}
}
func TestRunHostInertRecoveryRoutesAndBorrowedOwnership(t *testing.T) {
	f := newRunHostFixture(t)
	b := f.base.base
	ctx := context.Background()
	path := "/api/v1/workspaces/" + b.session.WorkspaceID + "/runs"
	if f.owner.started || f.owner.supervisor != nil || !f.owner.runtime.UsesStore(b.store) {
		t.Fatal("construction activated or wrong state")
	}
	status(t, usageHostRequest(f.handler, "GET", path, "", b.token), 503)
	v, e := f.owner.service.Repository().Create(ctx, runwithotto.NewRun{WorkspaceID: b.session.WorkspaceID, Title: "recover actual", SourceKind: runwithotto.SourceChannel, SourceRef: "thread", Mode: runwithotto.SingleAgent, OriginKind: runwithotto.OriginUI, CreatedBy: b.session.CreatedBy})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.owner.service.Repository().SetStatus(ctx, v.ID, runwithotto.StatusExecuting); e != nil {
		t.Fatal(e)
	}
	if e = f.owner.Start(ctx); e != nil {
		t.Fatal(e)
	}
	got, e := f.owner.service.Repository().Get(ctx, v.ID)
	if e != nil || got.Status != runwithotto.StatusFailed || got.Error == nil || *got.Error != "interrupted by daemon restart" {
		t.Fatal(got, e)
	}
	if e = f.owner.Start(ctx); e != nil {
		t.Fatal(e)
	}
	es, e := f.owner.service.Repository().ListEvents(ctx, v.ID)
	if e != nil || len(es) != 1 {
		t.Fatal(es, e)
	}
	for _, route := range runwithotto.HTTPBindings() {
		status(t, usageHostRequest(f.handler, route.Method, route.Pattern, "", ""), 401)
	}
	status(t, usageHostRequest(f.handler, "GET", path, "", b.token), 200)
	status(t, usageHostRequest(f.handler, "HEAD", path, "", b.token), 200)
	status(t, usageHostRequest(f.handler, "OPTIONS", path, "", ""), 405)
	status(t, usageHostRequest(f.handler, "GET", "/api/v1/workspaces/scratch/runs", "", ""), 401)
	w := usageHostRequest(f.handler, "GET", "/api/v1/workspaces/scratch/runs", "", b.token)
	if w.Code != 404 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	status(t, usageHostRequest(f.handler, "GET", "/api/v1/not-a-run", "", b.token), 418)
	f.owner.Close()
	status(t, usageHostRequest(f.handler, "GET", path, "", b.token), 503)
	if e = f.owner.Start(ctx); e == nil {
		t.Fatal("closed startup accepted")
	}
	if _, e = b.store.Reader.ExecContext(ctx, "SELECT 1"); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	if !b.owner.runtime.UsesStore(b.store) || b.options.Proof.ctx.Err() != nil || f.base.runtime.ctx.Err() != nil {
		t.Fatal("borrowed owners closed")
	}
}
func TestRunHostRejectsForeignGraphAndIncompleteBorrowers(t *testing.T) {
	f := newRunHostFixture(t)
	b := f.base.base
	otherBus, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	defer otherBus.Close()
	o := f.options
	o.Graph = workgraph.New(workgraph.NewRepo(b.store), otherBus)
	if r, e := composeRunWithOtto(b.ctx, b.store, b.tokens, b.policy, b.manager, b.providers, b.bus, o); e == nil || r != nil {
		t.Fatal("foreign bus accepted")
	}
	o = f.options
	o.Review = nil
	if r, e := composeRunWithOtto(b.ctx, b.store, b.tokens, b.policy, b.manager, b.providers, b.bus, o); e == nil || r != nil {
		t.Fatal("missing real review accepted")
	}
	c, cancel := context.WithCancel(b.ctx)
	cancel()
	if _, e := composeRunWithOtto(c, b.store, b.tokens, b.policy, b.manager, b.providers, b.bus, f.options); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestRunHostPublicWebhookFactoryRetainsOnboardingAndClose(t *testing.T) {
	f := newRunHostFixture(t)
	b := f.base.base
	if e := f.owner.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	h, e := f.owner.PublicHandler(nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, usageHostRequest(h, "POST", "/api/v1/webhooks/"+b.session.WorkspaceID+"/run", `{}`, ""), 404)
	status(t, usageHostRequest(h, "GET", "/api/v1/webhooks/"+b.session.WorkspaceID+"/run", "", ""), 405)
	f.owner.Close()
	status(t, usageHostRequest(h, "POST", "/api/v1/webhooks/"+b.session.WorkspaceID+"/run", `{}`, ""), 503)
}

func TestRunHostActualCredentialOrderingAndSourceHeadGrant(t *testing.T) {
	f := newRunHostFixture(t)
	b := f.base.base
	ctx := context.Background()
	if e := f.owner.Start(ctx); e != nil {
		t.Fatal(e)
	}
	managed, _, e := b.tokens.IssueSessionAPIToken(ctx, b.ownerID(), b.session.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.store.Writer.ExecContext(ctx, `UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, b.session.ID); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ action, want string }{{"approve", "cannot administer Otto"}, {"cancel", "read-only"}, {"open-pr", "read-only"}} {
		w := usageHostRequest(f.handler, "POST", "/api/v1/runs/missing/"+tc.action, "{invalid", managed)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatal(tc.action, w.Code, w.Body.String())
		}
	}
	if _, e = b.store.Writer.ExecContext(ctx, `UPDATE sessions SET meta_json='{}' WHERE id=?`, b.session.ID); e != nil {
		t.Fatal(e)
	}
	// open-pr is source ordinary write: root's agent may reach the real missing
	// run lookup, whereas approve remains a human gate even for that credential.
	status(t, usageHostRequest(f.handler, "POST", "/api/v1/runs/missing/open-pr", "", managed), 404)
	user, e := identity.New(b.store).Create(ctx, "run-member", "fixture", "Member", false)
	if e != nil {
		t.Fatal(e)
	}
	token, e := b.tokens.Issue(ctx, user.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + b.session.WorkspaceID + "/runs"
	w := usageHostRequest(f.handler, "GET", path, "", token)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires run_with_otto:view") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = access.NewGrantsRepo(b.store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.RunWithOtto, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	// Feature View passes, then workspace authorization still denies foreign data.
	w = usageHostRequest(f.handler, "GET", path, "", token)
	if w.Code != 403 || strings.Contains(w.Body.String(), "requires run_with_otto:") {
		t.Fatal(w.Code, w.Body.String())
	}
	status(t, usageHostRequest(f.handler, "GET", "/api/v1/runs/missing", "", token), 404)
	w = usageHostRequest(f.handler, "HEAD", path, "", token)
	if w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestRunHostCloseInterruptsActualAcceptedBodyAndStartup(t *testing.T) {
	t.Run("body", func(t *testing.T) {
		f := newRunHostFixture(t)
		b := f.base.base
		if e := f.owner.Start(context.Background()); e != nil {
			t.Fatal(e)
		}
		body := newIssuesReviewBody()
		defer body.Close()
		req := httptest.NewRequest("POST", "/api/v1/workspaces/"+b.session.WorkspaceID+"/runs", nil)
		req.Body = body
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+b.token)
		served := make(chan struct{})
		go func() { defer close(served); f.handler.ServeHTTP(httptest.NewRecorder(), req) }()
		select {
		case <-body.entered:
		case <-time.After(time.Second):
			t.Fatal("actual Run JSON not reading")
		}
		closed := make(chan struct{})
		go func() { defer close(closed); f.owner.Close() }()
		select {
		case <-closed:
		case <-time.After(time.Second):
			body.Close()
			<-closed
			t.Fatal("accepted body retained after Close")
		}
		select {
		case <-served:
		case <-time.After(time.Second):
			t.Fatal("handler not joined")
		}
	})
	t.Run("startup", func(t *testing.T) {
		f := newRunHostFixture(t)
		b := f.base.base
		b.store.Reader.SetMaxOpenConns(1)
		held, e := b.store.Reader.Conn(context.Background())
		if e != nil {
			t.Fatal(e)
		}
		defer held.Close()
		started := make(chan error, 1)
		go func() { started <- f.owner.Start(context.Background()) }()
		deadline := time.Now().Add(time.Second)
		for b.store.Reader.Stats().WaitCount == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if b.store.Reader.Stats().WaitCount == 0 {
			t.Fatal("actual recovery did not await selected reader")
		}
		closed := make(chan struct{})
		go func() { defer close(closed); f.owner.Close() }()
		select {
		case <-closed:
		case <-time.After(time.Second):
			held.Close()
			<-closed
			t.Fatal("startup join did not cancel DB wait")
		}
		if e = <-started; !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		if f.owner.started || f.owner.supervisor != nil {
			t.Fatal("failed recovery activated supervisor")
		}
	})
}

func TestRunHostMCPShareCeilingsAndOriginalWriterShutdown(t *testing.T) {
	f := newRunHostFixture(t)
	b := f.base.base
	ctx := context.Background()
	if e := f.owner.Start(ctx); e != nil {
		t.Fatal(e)
	}
	mcp, e := b.tokens.IssueMCPToken(ctx, b.ownerID(), nil)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := b.tokens.IssueShareToken(ctx, b.ownerID(), b.session.ID, auth.Viewer, 60, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ token, path, want string }{{mcp, "/api/v1/runs/missing/approve", "mcp-restricted"}, {share, "/api/v1/runs/missing/approve", "cannot administer Otto"}, {share, "/api/v1/runs/missing/cancel", "share token is scoped"}} {
		w := usageHostRequest(f.handler, "POST", tc.path, "{invalid", tc.token)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	// Authentication itself writes before the Run leaf's admission. The daemon
	// owner must still interrupt the original writer and join that accepted call.
	w := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/runs/missing", nil))
	}()
	defer func() { _ = w.SetWriteDeadline(time.Now()); <-done }()
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("real401 response did not block")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.owner.Close() }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		_ = w.SetWriteDeadline(time.Now())
		<-closed
		t.Fatal("auth writer not joined")
	}
}

func TestRunHostRecoverBeforeStartIsSerializedAndInert(t *testing.T) {
	f := newRunHostFixture(t)
	b := f.base.base
	ctx := context.Background()
	v, e := f.owner.service.Repository().Create(ctx, runwithotto.NewRun{WorkspaceID: b.session.WorkspaceID, Title: "critical recovery split", SourceKind: runwithotto.SourceChannel, SourceRef: "private", Mode: runwithotto.SingleAgent, OriginKind: runwithotto.OriginUI, CreatedBy: b.session.CreatedBy})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.owner.service.Repository().SetStatus(ctx, v.ID, runwithotto.StatusExecuting); e != nil {
		t.Fatal(e)
	}
	var workers sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() { defer workers.Done(); errs <- f.owner.Recover(ctx) }()
	}
	workers.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if !f.owner.recovered || f.owner.started || f.owner.supervisor != nil {
		t.Fatal("Recover activated producer or failed to retain completion")
	}
	got, e := f.owner.service.Repository().Get(ctx, v.ID)
	if e != nil || got.Status != runwithotto.StatusFailed || got.Error == nil || *got.Error != "interrupted by daemon restart" {
		t.Fatal(got, e)
	}
	ev, e := f.owner.service.Repository().ListEvents(ctx, v.ID)
	if e != nil || len(ev) != 1 {
		t.Fatal(ev, e)
	}
	status(t, usageHostRequest(f.handler, "GET", "/api/v1/workspaces/"+b.session.WorkspaceID+"/runs", "", b.token), 503)
	if e = f.owner.Start(ctx); e != nil {
		t.Fatal(e)
	}
	first := f.owner.supervisor
	if e = f.owner.Recover(ctx); e != nil {
		t.Fatal(e)
	}
	if e = f.owner.Start(ctx); e != nil {
		t.Fatal(e)
	}
	if first == nil || first != f.owner.supervisor {
		t.Fatal("supervisor not created exactly once")
	}
	ev, e = f.owner.service.Repository().ListEvents(ctx, v.ID)
	if e != nil || len(ev) != 1 {
		t.Fatal(ev, e)
	}
	f.owner.Close()
	if e = f.owner.Recover(ctx); e == nil {
		t.Fatal("closed recovery accepted")
	}
}
func TestRunHostRecoverCancellationAndQuarantineRemainRetryable(t *testing.T) {
	for _, mode := range []string{"caller", "owner", "quarantine"} {
		t.Run(mode, func(t *testing.T) {
			f := newRunHostFixture(t)
			b := f.base.base
			if mode == "quarantine" {
				marker := filepath.Join(f.owner.dir, "OTTO_MIGRATION_VALIDATION_ONLY")
				if e := os.WriteFile(marker, []byte("owned fixture"), 0600); e != nil {
					t.Fatal(e)
				}
				if e := f.owner.Recover(context.Background()); e == nil || !strings.Contains(e.Error(), "validation-only") {
					t.Fatal(e)
				}
				if f.owner.recovered || f.owner.started {
					t.Fatal("quarantine recovered")
				}
				return
			}
			b.store.Reader.SetMaxOpenConns(1)
			held, e := b.store.Reader.Conn(context.Background())
			if e != nil {
				t.Fatal(e)
			}
			defer held.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- f.owner.Recover(ctx) }()
			deadline := time.Now().Add(time.Second)
			for b.store.Reader.Stats().WaitCount == 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if b.store.Reader.Stats().WaitCount == 0 {
				t.Fatal("recovery did not reach actual DB wait")
			}
			if mode == "owner" {
				f.owner.Close()
			} else {
				cancel()
			}
			select {
			case e = <-done:
				if !errors.Is(e, context.Canceled) {
					t.Fatal(e)
				}
			case <-time.After(time.Second):
				held.Close()
				t.Fatal("recovery cancellation not joined")
			}
			if f.owner.recovered || f.owner.started || f.owner.supervisor != nil {
				t.Fatal("failed recovery activated")
			}
			if mode == "caller" {
				held.Close()
				if e = f.owner.Recover(context.Background()); e != nil {
					t.Fatal("retry recovery", e)
				}
				if !f.owner.recovered || f.owner.started {
					t.Fatal("retry did not remain inert")
				}
			}
		})
	}
}
