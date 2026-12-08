package daemon

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIntegratedUsageCloseInterruptsMountedExtractionAndPreservesStore(t *testing.T) {
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "mounted-usage-close-root", true)
	rejected := newUsageStalledBody()
	defer rejected.Close()
	req := usageBodyRequest(rejected, "")
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	out := httptest.NewRecorder()
	f.app.handler.ServeHTTP(out, req)
	if out.Code != 401 {
		t.Fatal(out.Code, out.Body.String())
	}
	usageBodyUntouched(t, rejected)
	body := newUsageStalledBody()
	defer body.Close()
	req = usageBodyRequest(body, token)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("mounted handler never entered extraction")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		body.Close()
		<-closed
		t.Fatal("application Close failed to interrupt mounted extraction")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("application returned before usage request joined")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("application closed borrowed Store", e)
	}
	denied := newUsageStalledBody()
	defer denied.Close()
	req = usageBodyRequest(denied, token)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	out = httptest.NewRecorder()
	f.app.handler.ServeHTTP(out, req)
	if out.Code != 503 {
		t.Fatal(out.Code, out.Body.String())
	}
	usageBodyUntouched(t, denied)
}

func TestIntegratedUsageValidationMarkerPrecedesHomeLookupAndActivation(t *testing.T) {
	ctx := context.Background()
	store, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	dir, e := ownedStateDirectory(ctx, store)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte(`{"validation_only":true}`), 0600); e != nil {
		t.Fatal(e)
	}
	opts := privateFixtureBootOptions(t)
	var homes, locates atomic.Int32
	opts.Home = func() (string, bool) { homes.Add(1); return "", false }
	opts.Usage.Engine.Locate = func(*string) (string, error) { locates.Add(1); return "", nil }
	app, e := newApplication(ctx, store, opts)
	if app != nil {
		app.Close()
		t.Fatal("validation-only app activated")
	}
	if e == nil || !strings.Contains(e.Error(), "validation-only") {
		t.Fatal(e)
	}
	if homes.Load() != 0 || locates.Load() != 0 {
		t.Fatal("validation marker checked after discovery", homes.Load(), locates.Load())
	}
	for _, name := range []string{"usage-ingestion.sqlite3", "clickhouse"} {
		if _, e = os.Stat(filepath.Join(dir, name)); !os.IsNotExist(e) {
			t.Fatal("refused app touched usage storage", name, e)
		}
	}
	if e = store.Reader.PingContext(ctx); e != nil {
		t.Fatal("refused app closed borrowed Store", e)
	}
}
