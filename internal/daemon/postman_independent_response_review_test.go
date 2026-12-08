package daemon

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestReviewPostmanCloseInterruptsOriginalResponseWriter(t *testing.T) {
	f := newAPIClientHostFixture(t)
	r := f.compose(t, context.Background())
	w := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
	handled := make(chan struct{})
	go func() {
		defer close(handled)
		dispatchAPIClient(http.NotFoundHandler(), r).ServeHTTP(w, f.request("POST", f.path("postman/sync"), `{}`))
	}()
	defer func() { _ = w.SetWriteDeadline(time.Now()); <-handled }()
	select {
	case <-w.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("actual missing-key response did not reach writer")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(250 * time.Millisecond):
		_ = w.SetWriteDeadline(time.Now())
		<-closed
		t.Fatal("API-client Close did not interrupt and join admitted Postman response write")
	}
}
