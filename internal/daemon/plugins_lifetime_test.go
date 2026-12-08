package daemon

import (
	"context"
	"net"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/plugins/protocol"
	"otto/internal/secrets"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type pluginHostLifetimeWriter struct {
	*notificationHostWriter
	write atomic.Bool
}

func (w *pluginHostLifetimeWriter) SetWriteDeadline(time.Time) error { w.write.Store(true); return nil }

func TestPluginsHTTPCompositionUsesSupervisorLifetimeAndJoinsBody(t *testing.T) {
	f := newNotificationHostFixture(t)
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	vault := secrets.NewFileStore(t.TempDir())
	manager, handler, e := composePlugins(f.store, f.tokens, access.NewGrantsRepo(f.store), f.dir, BootOptions{pluginHostAPI: "http://" + listener.Addr().String() + "/api/v1/plugin-host", PluginsHome: t.TempDir(), Secrets: vault})
	if e != nil {
		t.Fatal(e)
	}
	defer manager.Close()
	closer, ok := handler.(interface{ Close(context.Context) error })
	if !ok {
		t.Fatal("actual composed plugin HTTP has no lifetime owner")
	}
	read := new(atomic.Bool)
	body := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: read}
	var once sync.Once
	release := func() { once.Do(func() { close(body.mayReturn) }) }
	defer release()
	defer body.notificationHostBody.Close()
	writer := &pluginHostLifetimeWriter{notificationHostWriter: &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: read, wrote: make(chan struct{})}}
	req := httptest.NewRequest("POST", "/api/v1/plugin-host/agents/run", nil)
	req.Header.Set("Content-Type", "application/json")
	req.Body = body
	handled := make(chan struct{})
	go func() { defer close(handled); handler.ServeHTTP(writer, req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("real composed host JSON not admitted")
	}
	// Stop the actual captured supervisor lifetime. HTTP interruption must follow,
	// and its explicit Close must retain the blocked callback until release.
	manager.Close()
	select {
	case <-body.started:
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP did not capture actual supervisor lifetime")
	}
	if !writer.write.Load() || body.beforeDeadline.Load() {
		t.Fatal("captured original deadlines/body order")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if e = closer.Close(ctx); e != context.DeadlineExceeded {
		t.Fatal("callback owner dropped", e)
	}
	release()
	if e = closer.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("composed host handler not joined")
	}
	if e = f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed state closed", e)
	}
	if e = vault.Put("after-http-owner-close", "private"); e != nil {
		t.Fatal("borrowed secrets closed", e)
	}
}
func TestPluginsHTTPCompositionCloseKeepsSupervisorBorrowed(t *testing.T) {
	f := newNotificationHostFixture(t)
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	manager, handler, e := composePlugins(f.store, f.tokens, access.NewGrantsRepo(f.store), f.dir, BootOptions{pluginHostAPI: "http://" + listener.Addr().String() + "/api/v1/plugin-host", PluginsHome: t.TempDir(), Secrets: secrets.NewFileStore(t.TempDir())})
	if e != nil {
		t.Fatal(e)
	}
	defer manager.Close()
	closer, ok := handler.(interface{ Close(context.Context) error })
	if !ok {
		t.Fatal("missing actual plugin HTTP owner")
	}
	if e = closer.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if manager.Context().Err() != nil {
		t.Fatal("HTTP closed borrowed supervisor")
	}
	if _, e = manager.Registry().Upsert(context.Background(), protocol.Record{Slug: "after-close", Name: "After close", Source: t.TempDir(), Exec: []string{"never-launched"}, Token: "private", InstalledAt: "2026-10-24T00:00:00Z"}); e != nil {
		t.Fatal("borrowed registry unavailable", e)
	}
}
