package httpapi

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type pluginHeldBody struct {
	entered, readStop, closeEntered, release chan struct{}
	readOnce, closeOnce                      sync.Once
	closes                                   atomic.Int32
	readDeadline, writeDeadline              *atomic.Bool
	badOrder                                 atomic.Bool
}

func newPluginHeldBody(read, write *atomic.Bool) *pluginHeldBody {
	return &pluginHeldBody{entered: make(chan struct{}), readStop: make(chan struct{}), closeEntered: make(chan struct{}), release: make(chan struct{}), readDeadline: read, writeDeadline: write}
}
func (b *pluginHeldBody) Read(p []byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.readStop
	return 0, io.EOF
}
func (b *pluginHeldBody) Close() error {
	b.closes.Add(1)
	b.closeOnce.Do(func() {
		if !b.readDeadline.Load() || !b.writeDeadline.Load() {
			b.badOrder.Store(true)
		}
		close(b.readStop)
		close(b.closeEntered)
	})
	<-b.release
	return nil
}

type pluginDeadlineWriter struct {
	header                                             http.Header
	read, write                                        atomic.Bool
	entered, unblock, deadlineEntered, deadlineRelease chan struct{}
	enterOnce, writeOnce                               sync.Once
	holdWrite                                          bool
}

func newPluginDeadlineWriter() *pluginDeadlineWriter {
	return &pluginDeadlineWriter{header: make(http.Header), entered: make(chan struct{}), unblock: make(chan struct{}), deadlineEntered: make(chan struct{}), deadlineRelease: make(chan struct{})}
}
func (w *pluginDeadlineWriter) Header() http.Header { return w.header }
func (w *pluginDeadlineWriter) WriteHeader(int)     {}
func (w *pluginDeadlineWriter) Write(p []byte) (int, error) {
	if !w.holdWrite {
		return len(p), nil
	}
	w.enterOnce.Do(func() { close(w.entered) })
	<-w.unblock
	return 0, net.ErrClosed
}
func (w *pluginDeadlineWriter) SetReadDeadline(time.Time) error { w.read.Store(true); return nil }
func (w *pluginDeadlineWriter) SetWriteDeadline(time.Time) error {
	if !w.read.Load() {
		return errors.New("write before read deadline")
	}
	w.write.Store(true)
	if w.holdWrite {
		w.writeOnce.Do(func() { close(w.unblock); close(w.deadlineEntered) })
		<-w.deadlineRelease
	}
	return nil
}
func pluginWait(t *testing.T, c <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(3 * time.Second):
		t.Fatal(what)
	}
}

func TestPluginHTTPCloseJoinsOriginalBodyAndRetainsTimedOutOwner(t *testing.T) {
	f := newFixture(t)
	h := f.handler.(*Handler)
	writer := newPluginDeadlineWriter()
	body := newPluginHeldBody(&writer.read, &writer.write)
	var once sync.Once
	release := func() { once.Do(func() { close(body.release) }) }
	defer func() { release(); body.Close() }()
	req := httptest.NewRequest("POST", "/api/v1/plugin-host/agents/run", nil)
	req.Header.Set("Content-Type", "application/json")
	req.Body = body
	handled := make(chan struct{})
	go func() { defer close(handled); h.ServeHTTP(writer, req) }()
	pluginWait(t, body.entered, "source Json body not admitted")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if e := h.Close(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("Close discarded blocked original callback ownership", e)
	}
	pluginWait(t, body.closeEntered, "original body Close not reached")
	if body.badOrder.Load() || !writer.read.Load() || !writer.write.Load() {
		t.Fatal("both original transport deadlines must precede Body.Close")
	}
	untouched := newPluginHeldBody(&writer.read, &writer.write)
	defer func() { close(untouched.release); untouched.Close() }()
	late := httptest.NewRequest("POST", "/api/v1/plugin-host/agents/run", nil)
	late.Body = untouched
	response := httptest.NewRecorder()
	h.ServeHTTP(response, late)
	if response.Code != 503 || untouched.closes.Load() != 0 {
		t.Fatal("late admission/body touched", response.Code, untouched.closes.Load())
	}
	release()
	if e := h.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	pluginWait(t, handled, "handler not joined")
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed state closed", e)
	}
	if e := h.o.Host.(*SQLHost).secrets.Put("after-http-close", "private"); e != nil {
		t.Fatal("borrowed secrets closed", e)
	}
}
func TestPluginHTTPCloseInterruptsOriginalWriterAndJoinsDeadlineCallback(t *testing.T) {
	f := newFixture(t)
	h := f.handler.(*Handler)
	p := pluginEnabledWithoutChild(t, f)
	writer := newPluginDeadlineWriter()
	writer.holdWrite = true
	var once sync.Once
	release := func() { once.Do(func() { close(writer.deadlineRelease) }) }
	defer release()
	req := httptest.NewRequest("GET", "/api/v1/plugin-host/repos", nil)
	req.Header.Set("Authorization", "Bearer "+p.Token)
	handled := make(chan struct{})
	go func() { defer close(handled); h.ServeHTTP(writer, req) }()
	pluginWait(t, writer.entered, "actual repo response writer not entered")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if e := h.Close(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("Close returned before original write-deadline callback", e)
	}
	pluginWait(t, writer.deadlineEntered, "original writer deadline not interrupted")
	release()
	if e := h.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	pluginWait(t, handled, "original writer handler not joined")
}
func TestPluginHTTPCloseJoinsActualBorrowedSecretGet(t *testing.T) {
	f := newFixture(t)
	h := f.handler.(*Handler)
	p := pluginEnabledWithoutChild(t, f)
	host := h.o.Host.(*SQLHost)
	held := &pluginHeldSecrets{SecretStore: host.secrets, entered: make(chan struct{}), release: make(chan struct{}), finished: make(chan string, 1)}
	host.secrets = held
	var once sync.Once
	release := func() { once.Do(func() { close(held.release) }) }
	defer release()
	req := httptest.NewRequest("GET", "/api/v1/plugin-host/jira/credentials?account=jira", nil)
	req.Header.Set("Authorization", "Bearer "+p.Token)
	handled := make(chan struct{})
	go func() { defer close(handled); h.ServeHTTP(httptest.NewRecorder(), req) }()
	pluginWait(t, held.entered, "actual secret lookup not entered")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if e := h.Close(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("uninterruptible borrowed Get lost ownership", e)
	}
	release()
	if e := h.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	pluginWait(t, handled, "actual secret handler not joined")
	if e := held.SecretStore.Put("after-close", "private"); e != nil {
		t.Fatal("borrowed store no longer live", e)
	}
}
func TestPluginHTTPCapturedLifetimeCancelsAndConstructorStaysInert(t *testing.T) {
	f := newFixture(t)
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := f.handler.(*Handler).o
	opts.Context = parent
	handler, e := New(opts)
	if e != nil {
		t.Fatal(e)
	}
	h := handler.(*Handler)
	writer := newPluginDeadlineWriter()
	body := newPluginHeldBody(&writer.read, &writer.write)
	close(body.release)
	defer body.Close()
	req := httptest.NewRequest("POST", "/api/v1/plugin-host/agents/run", nil)
	req.Header.Set("Content-Type", "application/json")
	req.Body = body
	handled := make(chan struct{})
	go func() { defer close(handled); h.ServeHTTP(writer, req) }()
	pluginWait(t, body.entered, "captured lifetime body not entered")
	cancel()
	pluginWait(t, handled, "captured cancellation did not join body")
	if e = h.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if body.badOrder.Load() {
		t.Fatal("captured cancellation deadline order")
	}
	if _, e = New(opts); !errors.Is(e, context.Canceled) {
		t.Fatal("canceled explicit lifetime accepted", e)
	}
}
