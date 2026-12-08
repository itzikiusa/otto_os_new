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

// This body deliberately ignores context cancellation. Closing must interrupt
// accepted extraction; a merely canceled downstream request cannot do so.
type usageStalledBody struct {
	entered, closed     chan struct{}
	readOnce, closeOnce sync.Once
}

func newUsageStalledBody() *usageStalledBody {
	return &usageStalledBody{entered: make(chan struct{}), closed: make(chan struct{})}
}
func (b *usageStalledBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *usageStalledBody) Close() error { b.closeOnce.Do(func() { close(b.closed) }); return nil }
func usageBodyRequest(body io.ReadCloser, token string) *http.Request {
	r := httptest.NewRequest("PUT", "/api/v1/usage/config", nil)
	r.Body = body
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}
func usageBodyUntouched(t *testing.T, b *usageStalledBody) {
	t.Helper()
	select {
	case <-b.entered:
		t.Error("rejected body read")
	default:
	}
	select {
	case <-b.closed:
		t.Error("rejected body closed")
	default:
	}
}
func TestUsageHostCloseInterruptsAndJoinsStalledJSONBody(t *testing.T) {
	f := newUsageHostFixture(t)
	runtime := f.compose(t)
	unauth := newUsageStalledBody()
	defer unauth.Close()
	w := httptest.NewRecorder()
	runtime.ServeHTTP(w, usageBodyRequest(unauth, ""))
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	usageBodyUntouched(t, unauth)
	body := newUsageStalledBody()
	defer body.Close()
	handled := make(chan struct{})
	out := httptest.NewRecorder()
	go func() { defer close(handled); runtime.ServeHTTP(out, usageBodyRequest(body, f.token)) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("authenticated request did not enter JSON extraction")
	}
	closed := make(chan error, 1)
	go func() { closed <- runtime.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		_ = body.Close()
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			t.Fatal("cleanup still blocked")
		}
		<-handled
		t.Fatal("Close did not interrupt accepted Body.Read; manual fixture close was required")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("accepted JSON handler not joined")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("stalled body not closed")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
	denied := newUsageStalledBody()
	defer denied.Close()
	w = httptest.NewRecorder()
	runtime.ServeHTTP(w, usageBodyRequest(denied, f.token))
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	usageBodyUntouched(t, denied)
}
func TestUsageHostNilParentRejectedWithoutPanicOrActivation(t *testing.T) {
	f := newUsageHostFixture(t)
	defer func() {
		if v := recover(); v != nil {
			t.Fatalf("nil parent panicked rather than dependency rejection: %v", v)
		}
	}()
	r, e := composeUsage(nil, f.store, f.tokens, f.policy, f.manager, f.bus, f.opts)
	if e == nil || r != nil {
		if r != nil {
			r.Close()
		}
		t.Fatal(r, e)
	}
	if f.locates.Load() != 0 || f.watches.Load() != 0 {
		t.Fatal("invalid dependency activated usage")
	}
}

type usageJoinCloseBody struct {
	*usageStalledBody
	started, mayReturn   chan struct{}
	once                 sync.Once
	deadline             *atomic.Bool
	closedBeforeDeadline atomic.Bool
}

func (b *usageJoinCloseBody) Close() error {
	b.once.Do(func() {
		if !b.deadline.Load() {
			b.closedBeforeDeadline.Store(true)
		}
		_ = b.usageStalledBody.Close()
		close(b.started)
	})
	<-b.mayReturn
	return nil
}

type usageDeadlineWriter struct {
	*httptest.ResponseRecorder
	deadline *atomic.Bool
	wrote    chan struct{}
	once     sync.Once
}

func (w *usageDeadlineWriter) SetReadDeadline(time.Time) error { w.deadline.Store(true); return nil }

// io.WriteString otherwise reaches the embedded recorder directly and bypasses
// the completion signal; observe both standard response write interfaces.
func (w *usageDeadlineWriter) WriteString(text string) (int, error) { return w.Write([]byte(text)) }
func (w *usageDeadlineWriter) Write(raw []byte) (int, error) {
	w.once.Do(func() { close(w.wrote) })
	return w.ResponseRecorder.Write(raw)
}
func TestUsageHostShutdownJoinsBodyCloseCallback(t *testing.T) {
	f := newUsageHostFixture(t)
	runtime := f.compose(t)
	flag := &atomic.Bool{}
	body := &usageJoinCloseBody{usageStalledBody: newUsageStalledBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: flag}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(body.mayReturn) }) }
	defer release()
	defer body.usageStalledBody.Close()
	writer := &usageDeadlineWriter{ResponseRecorder: httptest.NewRecorder(), deadline: flag, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); runtime.ServeHTTP(writer, usageBodyRequest(body, f.token)) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("body read not entered")
	}
	closed := make(chan error, 1)
	go func() { closed <- runtime.Close() }()
	select {
	case <-body.started:
	case <-time.After(3 * time.Second):
		release()
		_ = body.usageStalledBody.Close()
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			t.Fatal("cleanup blocked")
		}
		<-handled
		t.Fatal("shutdown never invoked body-close callback")
	}
	select {
	case <-writer.wrote:
	case <-time.After(3 * time.Second):
		release()
		t.Fatal("interrupted body did not leave extraction")
	}
	if body.closedBeforeDeadline.Load() {
		release()
		t.Fatal("body closed before transport read deadline interruption")
	}
	select {
	case e := <-closed:
		t.Fatal("Close returned while accepted-body callback still owned resources", e)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("close callback did not join")
	}
	<-handled
}
func TestUsageHostCanceledLifetimeRejectsWithoutTouchingBody(t *testing.T) {
	f := newUsageHostFixture(t)
	ctx, cancel := context.WithCancel(f.ctx)
	runtime, e := composeUsage(ctx, f.store, f.tokens, f.policy, f.manager, f.bus, f.opts)
	if e != nil {
		t.Fatal(e)
	}
	defer runtime.Close()
	cancel()
	body := newUsageStalledBody()
	defer body.Close()
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); runtime.ServeHTTP(w, usageBodyRequest(body, f.token)) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = body.Close()
		<-done
		t.Fatal("canceled lifetime admitted JSON body")
	}
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	usageBodyUntouched(t, body)
}
