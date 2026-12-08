package sessionhttp

import (
	"context"
	"io"
	"net/http/httptest"
	"otto/internal/access"
	"sync"
	"testing"
	"time"
)

// Source: otto-server/src/policy.rs:75,105-113. Only literal GET lowers
// Agents to View; Axum's implicit HEAD handler still crosses the Edit gate.
// These requests use actual authentication, grants, owner service and SQLite.
func TestReviewOrdinaryRoomsHEADRetainsSourceEditGrant(t *testing.T) {
	f := setup(t)
	if _, e := f.store.Writer.ExecContext(context.Background(), "UPDATE users SET is_root=0 WHERE id=?", f.owner); e != nil {
		t.Fatal(e)
	}
	grants := access.NewGrantsRepo(f.store)
	if e := grants.SetGrants(context.Background(), f.owner, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{"/api/v1/rooms", "/api/v1/room-recaps"} {
		t.Run(path, func(t *testing.T) {
			request(t, f, "GET", path, f.token, "", 200)
			request(t, f, "HEAD", path, f.token, "", 403)
		})
	}
	if e := grants.SetGrants(context.Background(), f.owner, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{"/api/v1/rooms", "/api/v1/room-recaps"} {
		request(t, f, "HEAD", path, f.token, "", 200)
	}
}

type reviewBlockedRoomBody struct {
	entered             chan struct{}
	closed              chan struct{}
	readOnce, closeOnce sync.Once
}

func (b *reviewBlockedRoomBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.EOF
}
func (b *reviewBlockedRoomBody) Close() error {
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}

// HTTP ownership: Server.Close promises to join admitted requests, while its
// service/manager/state remain borrowed. A ResponseWriter need not implement
// deadlines; canceling context alone cannot interrupt an io.ReadCloser read.
func TestReviewOrdinaryRoomHTTPCloseReleasesAdmittedBody(t *testing.T) {
	f := setup(t)
	body := &reviewBlockedRoomBody{entered: make(chan struct{}), closed: make(chan struct{})}
	r := httptest.NewRequest("POST", "http://127.0.0.1/api/v1/room-join", body)
	r.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); f.h.ServeHTTP(httptest.NewRecorder(), r) }()
	defer func() { _ = body.Close(); <-done }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("request did not reach actual JSON extraction")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	if e := f.h.Close(ctx); e != nil {
		t.Fatalf("Close failed to interrupt and join admitted body read: %v", e)
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("Close returned without releasing admitted request body")
	}
	select {
	case <-done:
	default:
		t.Fatal("Close returned before admitted handler exited")
	}
}
