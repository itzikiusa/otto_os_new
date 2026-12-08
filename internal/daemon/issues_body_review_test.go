package daemon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// Read deliberately ignores request cancellation. A direct host must interrupt
// its accepted body, rather than relying on an eventual net/http Server.Close.
type issuesReviewBody struct {
	entered, closed     chan struct{}
	readOnce, closeOnce sync.Once
}

func newIssuesReviewBody() *issuesReviewBody {
	return &issuesReviewBody{entered: make(chan struct{}), closed: make(chan struct{})}
}
func (b *issuesReviewBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *issuesReviewBody) Close() error { b.closeOnce.Do(func() { close(b.closed) }); return nil }
func issuesReviewRequest(body io.ReadCloser, token string) *http.Request {
	r := httptest.NewRequest("POST", "/api/v1/issue/accounts", nil)
	r.Host = "localhost"
	r.RemoteAddr = "127.0.0.1:32123"
	r.Body = body
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}
func assertIssuesReviewBodyUntouched(t *testing.T, b *issuesReviewBody) {
	t.Helper()
	select {
	case <-b.entered:
		t.Error("rejected request body was read")
	default:
	}
	select {
	case <-b.closed:
		t.Error("rejected request body was closed")
	default:
	}
}

func TestDaemonIssuesCloseJoinsAcceptedStalledBody(t *testing.T) {
	f := newComposedIssuesFixture(t)
	unauthorized := newIssuesReviewBody()
	defer unauthorized.Close()
	denied := httptest.NewRecorder()
	f.handler.ServeHTTP(denied, issuesReviewRequest(unauthorized, ""))
	if denied.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated route status %d", denied.Code)
	}
	assertIssuesReviewBodyUntouched(t, unauthorized)

	body := newIssuesReviewBody()
	defer body.Close()
	handled := make(chan struct{})
	out := httptest.NewRecorder()
	go func() { defer close(handled); f.handler.ServeHTTP(out, issuesReviewRequest(body, f.token)) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("authenticated request never entered actual JSON extraction")
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		// Unblock the intentionally broken lifecycle before reporting RED so
		// fixture cleanup cannot retain a handler or borrowed SQLite connection.
		_ = body.Close()
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			t.Fatal("Close still blocked after fixture manually interrupted body")
		}
		<-handled
		t.Fatal("Issues Close could not interrupt and join accepted pre-engine body Read; it returned only after fixture manually closed the body")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("accepted handler survived Issues Close")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("accepted stalled body survived Issues Close")
	}
	if err := f.boot.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("Issues Close closed borrowed store", err)
	}
	rejected := newIssuesReviewBody()
	defer rejected.Close()
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, issuesReviewRequest(rejected, f.token))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("closed runtime status %d", w.Code)
	}
	assertIssuesReviewBodyUntouched(t, rejected)
}
