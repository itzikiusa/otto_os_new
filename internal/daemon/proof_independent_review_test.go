package daemon

import (
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"
)

// Original routes/proof.rs:431-434 Path<Id> rejects non-UTF8 path values
// before repository lookup. Exercise the real composed auth/policy/HTTP leaf.
func TestReviewProofHostRejectsInvalidUTF8Path(t *testing.T) {
	f := newProofHostFixture(t)
	r := f.compose(t)
	for _, method := range []string{"GET", "HEAD"} {
		w := f.call(r, method, "/api/v1/proof-packs/%FF", "")
		if w.Code != 400 {
			t.Errorf("%s invalid UTF8 path: got %d, want source extraction 400", method, w.Code)
		}
		if method == "HEAD" && w.Body.Len() != 0 {
			t.Error("HEAD extraction rejection leaked body")
		}
	}
}

type reviewProofBlockedWriter struct {
	header            http.Header
	entered, release  chan struct{}
	once, releaseOnce sync.Once
}

func (w *reviewProofBlockedWriter) Header() http.Header { return w.header }
func (w *reviewProofBlockedWriter) WriteHeader(int)     {}
func (w *reviewProofBlockedWriter) Write([]byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return 0, errors.New("private response interrupted")
}
func (w *reviewProofBlockedWriter) SetWriteDeadline(time.Time) error {
	w.releaseOnce.Do(func() { close(w.release) })
	return nil
}

// Close owns admitted response writes as well as request bodies. A supported
// response-controller write deadline must interrupt a slow reader before the
// handler can be joined; the daemon's actual server has no WriteTimeout.
func TestReviewProofHostCloseInterruptsAdmittedResponseWrite(t *testing.T) {
	f := newProofHostFixture(t)
	r := f.compose(t)
	w := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
	handlerDone := make(chan struct{})
	go func() {
		defer close(handlerDone)
		r.ServeHTTP(w, f.request("GET", "/api/v1/workspaces/"+f.workspace+"/proof-packs", ""))
	}()
	defer func() { _ = w.SetWriteDeadline(time.Now()); <-handlerDone }()
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("actual owned list handler did not reach response")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(250 * time.Millisecond):
		_ = w.SetWriteDeadline(time.Now())
		<-closed
		t.Fatal("Proof.Close did not interrupt and join admitted response write")
	}
	select {
	case <-handlerDone:
	default:
		t.Fatal("Close returned before admitted response completed")
	}
}
