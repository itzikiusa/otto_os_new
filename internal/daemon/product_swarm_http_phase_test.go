package daemon

import (
	"context"
	"errors"
	"net/http/httptest"
	"otto/internal/core"
	"otto/internal/product"
	"sync"
	"testing"
	"time"
)

func TestProductSwarmHTTPPhaseTimeoutRetryRetainsDomainAndBorrowedOwners(t *testing.T) {
	f := newSwarmHostFixture(t)
	p := f.options.Product
	if e := bindProductSwarm(p, f.runtime); e != nil {
		t.Fatal(e)
	}
	body := &productHeldBody{entered: make(chan struct{}), closing: make(chan struct{}), released: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(body.released) }) }
	defer release()
	defer func() { release(); _ = p.Close(context.Background()) }()
	req := httptest.NewRequest("POST", "/api/v1/product/stories/held-http-phase/discover", nil)
	req.Body = body
	req.Header.Set("Authorization", "Bearer "+f.base.token)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); p.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("accepted bridge body not entered")
	}
	cap, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if e := p.CloseHTTP(cap); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	select {
	case <-body.closing:
	case <-time.After(time.Second):
		t.Fatal("original close callback absent")
	}
	select {
	case <-done:
		t.Fatal("HTTP phase released admission before callback joined")
	default:
	}
	f.runtime.mu.Lock()
	closed := f.runtime.closed
	f.runtime.mu.Unlock()
	if closed {
		t.Fatal("HTTP phase closed borrowed Swarm")
	}
	// This enters the actual domain task registry and real source lookup. Missing
	// story must remain NotFound, rather than a closed-domain admission conflict.
	_, e := p.launcher.InjectSession(context.Background(), f.base.owner, f.base.session.WorkspaceID, "missing-domain-still-owned", product.InjectSessionRequest{}, f.base.token)
	status, _ := core.AsProblem(e)
	if status != 404 {
		t.Fatal("HTTP-only phase closed Product domain", e)
	}
	if e = f.base.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
	release()
	if e = p.CloseHTTP(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e = p.CloseHTTP(context.Background()); e != nil {
		t.Fatal("HTTP phase not idempotent", e)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("HTTP phase did not join")
	}
	if e = p.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	_, e = p.launcher.InjectSession(context.Background(), f.base.owner, f.base.session.WorkspaceID, "missing-domain-now-closed", product.InjectSessionRequest{}, f.base.token)
	status, _ = core.AsProblem(e)
	if status != 409 {
		t.Fatal("full Close left domain admission alive", e)
	}
	if e = f.base.store.Reader.Ping(); e != nil {
		t.Fatal("full Product Close released borrowed Store", e)
	}
}
