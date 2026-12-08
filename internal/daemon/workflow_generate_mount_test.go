//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"testing"
	"time"
)

func TestResidualWorkflowGenerateActualNoStartMount(t *testing.T) {
	ctx := context.Background()
	db, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	o := privateFixtureBootOptions(t)
	o.apiOrigin = "http://127.0.0.1:47991"
	app, e := newApplication(ctx, db, o)
	if e != nil {
		t.Fatal(e)
	}
	defer app.Close()
	path := "/api/v1/workspaces/01ARZ3NDEKTSV4RRFFQ69G5FAV/workflows/generate"
	for _, method := range []string{"POST", "HEAD", "PUT"} {
		w := call(t, app.handler, method, path, "{", "", nil)
		if w.Code != 401 {
			t.Fatalf("actual unmounted %s: %d %s", method, w.Code, w.Body.String())
		}
	}
}

type generationBlockedTurn struct{ started, canceled, release chan struct{} }

func (f *generationBlockedTurn) RunAgent(ctx context.Context, _ string, _ string, _ *string, _ time.Duration) (string, error) {
	close(f.started)
	<-ctx.Done()
	close(f.canceled)
	<-f.release
	return "", ctx.Err()
}
func TestResidualWorkflowGenerationCloseCancelsAndJoinsAcceptedTurn(t *testing.T) {
	f := newUsageHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: f.opts.Home, DataDir: t.TempDir(), Isolated: true})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	usage := f.compose(t)
	fake := &generationBlockedTurn{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	owner, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, providers, f.bus, usage, workflowHostOptions{Home: f.opts.Home, APIOrigin: f.opts.APIOrigin, Git: gitservice.NewStore(f.store), Generation: fake})
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close()
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response <- usageHostRequest(dispatchWorkflows(http.NotFoundHandler(), owner), "POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/workflows/generate", `{"description":"a new flow"}`, f.token)
	}()
	select {
	case <-fake.started:
	case <-time.After(3 * time.Second):
		t.Fatal("no generation turn")
	}
	closed := make(chan struct{})
	go func() { owner.Close(); close(closed) }()
	select {
	case <-fake.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("accepted generation not canceled")
	}
	select {
	case <-closed:
		t.Fatal("owner returned before accepted turn joined")
	default:
	}
	close(fake.release)
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("owner did not join")
	}
	if w := <-response; w.Code == 200 {
		t.Fatal("canceled generation persisted", w.Body.String())
	}
	rows, e := owner.store.List(f.ctx, f.session.WorkspaceID)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	if _, e = f.manager.Get(f.ctx, f.session.ID); e != nil {
		t.Fatal("borrowed manager closed", e)
	}
	if e = f.store.Reader.PingContext(f.ctx); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}
