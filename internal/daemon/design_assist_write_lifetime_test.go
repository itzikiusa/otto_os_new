package daemon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type designAssistBlockedWriter struct {
	*httptest.ResponseRecorder
	entered, deadline, mayReturn chan struct{}
	enterOnce, deadlineOnce      sync.Once
	read, write                  atomic.Bool
}

func (w *designAssistBlockedWriter) SetReadDeadline(time.Time) error { w.read.Store(true); return nil }
func (w *designAssistBlockedWriter) SetWriteDeadline(time.Time) error {
	w.write.Store(true)
	w.deadlineOnce.Do(func() { close(w.deadline) })
	return nil
}
func (w *designAssistBlockedWriter) Write([]byte) (int, error) {
	w.enterOnce.Do(func() { close(w.entered) })
	<-w.deadline
	<-w.mayReturn
	return 0, context.DeadlineExceeded
}

type designAssistDeadlineBody struct {
	writer     *designAssistBlockedWriter
	closed     chan struct{}
	once       sync.Once
	wrongOrder atomic.Bool
}

func (b *designAssistDeadlineBody) Read([]byte) (int, error) { return 0, io.EOF }
func (b *designAssistDeadlineBody) Close() error {
	b.once.Do(func() {
		if !b.writer.read.Load() || !b.writer.write.Load() {
			b.wrongOrder.Store(true)
		}
		close(b.closed)
	})
	return nil
}

func TestDesignAssistBothOwnersInterruptOriginalWriteAndJoin(t *testing.T) {
	for _, bound := range []bool{false, true} {
		name := "standalone"
		if bound {
			name = "existing-design-owner"
		}
		t.Run(name, func(t *testing.T) {
			f, manager, providers, o := privateDesignAssistHost(t)
			r, e := composeDesignAssist(context.Background(), f.store, f.bus, manager, providers, o)
			if e != nil {
				t.Fatal(e)
			}
			defer r.Close(context.Background())
			var handler http.Handler = r
			closeOwner := func() error { return r.Close(context.Background()) }
			if bound {
				if e = bindDesignAssist(o.Design, r); e != nil {
					t.Fatal(e)
				}
				handler = o.Design
				closeOwner = o.Design.Close
			}
			id := f.create(t, o.Design)
			w := &designAssistBlockedWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), deadline: make(chan struct{}), mayReturn: make(chan struct{})}
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { w.deadlineOnce.Do(func() { close(w.deadline) }); close(w.mayReturn) }) }
			defer release()
			body := &designAssistDeadlineBody{writer: w, closed: make(chan struct{})}
			req := f.request("GET", "/api/v1/design/artifacts/"+id+"/assist", "")
			req.Body = body
			handled := make(chan struct{})
			go func() { defer close(handled); handler.ServeHTTP(w, req) }()
			select {
			case <-w.entered:
			case <-time.After(time.Second):
				t.Fatal("actual reply did not enter original writer")
			}
			stopped := make(chan error, 1)
			go func() { stopped <- closeOwner() }()
			select {
			case <-w.deadline:
			case <-time.After(time.Second):
				release()
				<-stopped
				<-handled
				t.Fatal("Close did not interrupt original response writer")
			}
			select {
			case <-body.closed:
			case <-time.After(time.Second):
				t.Fatal("original body callback did not run")
			}
			if body.wrongOrder.Load() {
				t.Error("original read/write deadlines must precede Body.Close")
			}
			select {
			case e := <-stopped:
				t.Fatal("Close abandoned active original writer", e)
			case <-time.After(20 * time.Millisecond):
			}
			release()
			select {
			case e := <-stopped:
				if e != nil {
					t.Fatal(e)
				}
			case <-time.After(time.Second):
				t.Fatal("Close did not join interrupted writer")
			}
			<-handled
			if e = f.store.Reader.Ping(); e != nil {
				t.Fatal("borrowed store closed", e)
			}
		})
	}
}
