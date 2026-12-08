package daemon

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/state"
)

// No plugin is enabled and no child is launched. This exercises the actual
// mounted route and application shutdown ordering over the composed owners.
func TestIndependentApplicationPluginHTTPCloseJoinsBeforeBorrowers(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.pluginHostAPI = o.apiOrigin + "/api/v1/plugin-host"
		o.PluginsHome = filepath.Join(t.TempDir(), "owned-plugin-home")
	})
	if f.app.plugins == nil || f.app.pluginHTTP == nil {
		t.Fatal("actual plugin owner missing")
	}
	read := new(atomic.Bool)
	body := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: read}
	var once sync.Once
	release := func() { once.Do(func() { close(body.mayReturn) }) }
	defer release()
	defer body.notificationHostBody.Close()
	writer := &pluginHostLifetimeWriter{notificationHostWriter: &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: read, wrote: make(chan struct{})}}
	req := httptest.NewRequest("POST", "/api/v1/plugin-host/agents/run", nil)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:32123"
	req.Header.Set("Content-Type", "application/json")
	req.Body = body
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(writer, req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("actual mounted plugin body not admitted")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-body.started:
	case <-time.After(3 * time.Second):
		t.Fatal("application did not interrupt original plugin body")
	}
	if !writer.write.Load() || body.beforeDeadline.Load() {
		t.Error("application did not deadline both original transport directions before closing body")
	}
	// It must retain HTTP ownership BEFORE closing the actual supervisor. The
	// callback remains held even after Read unblocks and the route returns.
	if f.app.plugins.Context().Err() != nil {
		t.Error("borrowed supervisor closed before plugin HTTP callback joined")
	}
	select {
	case <-closed:
		t.Error("application Close returned before original body callback joined")
	case <-time.After(30 * time.Millisecond):
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Error("borrowed state unavailable before HTTP join", e)
	}
	release()
	select {
	case <-handled:
	case <-time.After(3 * time.Second):
		t.Fatal("mounted handler not joined after release")
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("application Close did not finish after HTTP release")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("application closed borrowed Store", e)
	}
}
