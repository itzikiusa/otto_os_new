package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/k8s"
	"otto/internal/secrets"
	"otto/internal/state"
)

type refusedK8sExecutor struct{ calls atomic.Int32 }

func (x *refusedK8sExecutor) Execute(context.Context, k8s.Invocation) (k8s.CLIOutput, error) {
	x.calls.Add(1)
	return k8s.CLIOutput{}, errors.New("private fixture never executes installed tools")
}

type k8sHostFixture struct {
	boot     *bootFixture
	runtime  *k8sRuntime
	executor *refusedK8sExecutor
	options  k8sHostOptions
	secrets  secrets.SecretStore
	token    string
}

func newK8sHostFixture(t *testing.T) *k8sHostFixture {
	t.Helper()
	secret := secrets.NewFileStore(filepath.Join(t.TempDir(), "secrets"))
	boot := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secret })
	_, token := seedAccount(t, boot, "k8s-host-root", true)
	home, _ := boot.options.Home()
	empty := t.TempDir()
	x := &refusedK8sExecutor{}
	o := k8sHostOptions{Home: home, Environment: []string{"HOME=" + home, "PATH=" + empty}, Executor: x, Locator: &k8s.ToolLocator{Home: &home, Path: &empty, SystemBins: []string{}}}
	r, e := composeK8s(context.Background(), boot.store, auth.New(boot.store), authRoutePolicy{store: boot.store, grants: boot.app.grants}, boot.app.sessions, boot.app.eventBus, secret, boot.app.usage.engine, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := r.Close(); e != nil {
			t.Error(e)
		}
	})
	return &k8sHostFixture{boot, r, x, o, secret, token}
}
func TestK8sHostActualOfflineEngineRegistryAndBorrowedClose(t *testing.T) {
	f := newK8sHostFixture(t)
	if f.runtime.engine != f.boot.app.usage.engine {
		t.Fatal("K8s did not borrow same Usage engine")
	}
	fallback := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) })
	h := dispatchK8s(fallback, f.runtime)
	status(t, call(t, h, "GET", "/api/v1/k8s/status", "", "", nil), 401)
	out := call(t, h, "GET", "/api/v1/k8s/status", "", f.token, nil)
	status(t, out, 200)
	tools := jsonBody(t, out)
	for _, name := range []string{"kubectl", "k9s"} {
		if tools[name].(map[string]any)["installed"] != false {
			t.Fatal(tools)
		}
	}
	status(t, call(t, h, "POST", "/api/v1/k8s/status", "", f.token, nil), 405)
	head := call(t, h, "HEAD", "/api/v1/k8s/status", "", f.token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 {
		t.Fatal("HEAD body", head.Body.String())
	}
	status(t, call(t, h, "GET", "/api/v1/k8s/unknown", "", f.token, nil), 418)
	sub := f.boot.app.eventBus.Subscribe()
	defer sub.Close()
	out = call(t, h, "POST", "/api/v1/k8s/clusters", `{"name":"private saved context","context_name":"fixture-context"}`, f.token, nil)
	status(t, out, 201)
	var cluster k8s.Cluster
	if e := json.Unmarshal(out.Body.Bytes(), &cluster); e != nil || cluster.ID == "" {
		t.Fatal(cluster, e)
	}
	stored, e := k8s.NewClustersRepo(f.boot.store).Get(context.Background(), cluster.ID)
	if e != nil || stored.ContextName != "fixture-context" {
		t.Fatal(stored, e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for {
		ev, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal("actual cluster event absent", e)
		}
		if v, ok := ev.(events.K8sClusterUpdated); ok && v.ClusterID == cluster.ID {
			break
		}
	}
	status(t, call(t, h, "GET", "/api/v1/k8s/clusters/"+cluster.ID, "", f.token, nil), 200)
	if f.executor.calls.Load() != 0 {
		t.Fatal("construction/registry touched CLI", f.executor.calls.Load())
	}
	owned := f.runtime.tempDir
	if e = f.runtime.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(owned); !os.IsNotExist(e) {
		t.Fatal("owned temporary pool directory survived Close", e)
	}
	if e = f.boot.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
	cfg := f.boot.app.usage.engine.Config()
	cfg.Enabled = false
	cfg.RetentionDays = 731
	// Offline Reinit returns Upstream even when the engine is open. The source
	// closed branch returns before changing configuration; prove this borrowed
	// engine still accepts the actual configuration transition.
	_ = f.boot.app.usage.engine.Reinit(context.Background(), cfg)
	if got := f.boot.app.usage.engine.Config(); got.Enabled || got.RetentionDays != 731 {
		t.Fatal("borrowed Usage engine rejected configuration transition", got)
	}
}
func TestK8sHostCredentialGuardsBeforeExtractors(t *testing.T) {
	f := newK8sHostFixture(t)
	ctx := context.Background()
	user, token := seedAccount(t, f.boot, "k8s-host-reader", false)
	status(t, call(t, f.runtime, "GET", "/api/v1/k8s/status", "", token, nil), 403)
	if e := access.NewGrantsRepo(f.boot.store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.runtime, "GET", "/api/v1/k8s/status", "", token, nil), 200)
	mcp, e := auth.New(f.boot.store).IssueMCPToken(ctx, user.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	out := call(t, f.runtime, "POST", "/api/v1/k8s/clusters", "{", mcp, nil)
	if out.Code != 403 || !strings.Contains(out.Body.String(), "mcp-restricted") {
		t.Fatal(out.Code, out.Body.String())
	}
	status(t, call(t, f.runtime, "POST", "/api/v1/k8s/clusters", "{", token, nil), 403)
}
func TestK8sHostCloseCancelsAcceptedBodyJoinsAndRejectsAdmission(t *testing.T) {
	f := newK8sHostFixture(t)
	rejected := newUsageStalledBody()
	defer rejected.Close()
	req := usageBodyRequest(rejected, "")
	req.URL.Path = "/api/v1/k8s/clusters"
	req.Method = "POST"
	out := httptest.NewRecorder()
	f.runtime.ServeHTTP(out, req)
	if out.Code != 401 {
		t.Fatal(out.Code, out.Body.String())
	}
	usageBodyUntouched(t, rejected)
	body := newUsageStalledBody()
	defer body.Close()
	req = usageBodyRequest(body, f.token)
	req.URL.Path = "/api/v1/k8s/clusters"
	req.Method = "POST"
	handled := make(chan struct{})
	go func() { defer close(handled); f.runtime.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("JSON extraction not entered")
	}
	closed := make(chan error, 1)
	go func() { closed <- f.runtime.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		body.Close()
		select {
		case <-closed:
		case <-time.After(time.Second):
			t.Fatal("cleanup still blocked")
		}
		t.Fatal("Close required manual accepted body interruption")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("HTTP handler not joined")
	}
	denied := newUsageStalledBody()
	defer denied.Close()
	req = usageBodyRequest(denied, f.token)
	req.URL.Path = "/api/v1/k8s/clusters"
	req.Method = "POST"
	out = httptest.NewRecorder()
	f.runtime.ServeHTTP(out, req)
	if out.Code != 503 {
		t.Fatal(out.Code, out.Body.String())
	}
	usageBodyUntouched(t, denied)
}
func TestK8sHostMarkerAndMissingEngineRefusedBeforeConstructors(t *testing.T) {
	f := newK8sHostFixture(t)
	ctx := context.Background()
	policy := authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}
	if r, e := composeK8s(ctx, f.boot.store, auth.New(f.boot.store), policy, f.boot.app.sessions, f.boot.app.eventBus, f.secrets, nil, f.options); e == nil || r != nil {
		if r != nil {
			r.Close()
		}
		t.Fatal("missing actual engine accepted", e)
	}
	dir, e := ownedStateDirectory(ctx, f.boot.store)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte(`{}`), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := composeK8s(ctx, f.boot.store, auth.New(f.boot.store), policy, f.boot.app.sessions, f.boot.app.eventBus, f.secrets, f.boot.app.usage.engine, f.options); e == nil || r != nil {
		if r != nil {
			r.Close()
		}
		t.Fatal("validation profile accepted", e)
	}
	if f.executor.calls.Load() != 0 {
		t.Fatal("refused constructor executed CLI")
	}
}

func TestK8sHostLocatorUsesCapturedEnvironmentInsteadOfLaterProcessPath(t *testing.T) {
	f := newK8sHostFixture(t)
	hostile := t.TempDir()
	if e := os.WriteFile(filepath.Join(hostile, "kubectl"), []byte("fixture; must never execute"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", hostile)
	options := f.options
	options.Locator = &k8s.ToolLocator{Home: &options.Home, SystemBins: []string{}}
	r, e := composeK8s(context.Background(), f.boot.store, auth.New(f.boot.store), authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}, f.boot.app.sessions, f.boot.app.eventBus, f.secrets, f.boot.app.usage.engine, options)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	out := call(t, r, "GET", "/api/v1/k8s/status", "", f.token, nil)
	status(t, out, 200)
	if jsonBody(t, out)["kubectl"].(map[string]any)["installed"] != false || f.executor.calls.Load() != 0 {
		t.Fatal("locator escaped captured private environment", out.Body.String(), f.executor.calls.Load())
	}
}

func TestK8sHostShutdownJoinsBodyCloseCallbackThroughWriter(t *testing.T) {
	f := newK8sHostFixture(t)
	flag := &atomic.Bool{}
	body := &usageJoinCloseBody{usageStalledBody: newUsageStalledBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: flag}
	var released atomic.Bool
	release := func() {
		if released.CompareAndSwap(false, true) {
			close(body.mayReturn)
		}
	}
	defer release()
	defer body.usageStalledBody.Close()
	writer := &usageDeadlineWriter{ResponseRecorder: httptest.NewRecorder(), deadline: flag, wrote: make(chan struct{})}
	req := usageBodyRequest(body, f.token)
	req.URL.Path = "/api/v1/k8s/clusters"
	req.Method = "POST"
	handled := make(chan struct{})
	go func() { defer close(handled); f.runtime.ServeHTTP(writer, req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("extractor not entered")
	}
	closed := make(chan error, 1)
	go func() { closed <- f.runtime.Close() }()
	select {
	case <-body.started:
	case <-time.After(3 * time.Second):
		t.Fatal("body close callback not started")
	}
	if !flag.Load() || body.closedBeforeDeadline.Load() {
		t.Error("accepted transport not interrupted before Body.Close")
	}
	select {
	case e := <-closed:
		t.Fatal("Close returned before owned body callback joined", e)
	case <-time.After(20 * time.Millisecond):
	}
	release()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not complete after callback release")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("handler not joined")
	}
}

func TestK8sHostAllRequiredDependenciesFailBeforeConstruction(t *testing.T) {
	f := newK8sHostFixture(t)
	for _, name := range []string{"parent", "store", "auth", "policy-store", "policy-grants", "manager", "events", "secrets", "engine", "home"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Context(context.Background())
			store := f.boot.store
			tokens := auth.New(store)
			policy := authRoutePolicy{store: store, grants: f.boot.app.grants}
			manager := f.boot.app.sessions
			bus := f.boot.app.eventBus
			secret := f.secrets
			engine := f.boot.app.usage.engine
			opts := f.options
			switch name {
			case "parent":
				ctx = nil
			case "store":
				store = nil
			case "auth":
				tokens = nil
			case "policy-store":
				policy.store = nil
			case "policy-grants":
				policy.grants = nil
			case "manager":
				manager = nil
			case "events":
				bus = nil
			case "secrets":
				secret = nil
			case "engine":
				engine = nil
			case "home":
				opts.Home = ""
			}
			r, e := composeK8s(ctx, store, tokens, policy, manager, bus, secret, engine, opts)
			if r != nil {
				r.Close()
				t.Fatal("partial owner accepted invalid dependency")
			}
			if e == nil || !strings.Contains(e.Error(), "requires actual") {
				t.Fatal(e)
			}
		})
	}
	if f.executor.calls.Load() != 0 {
		t.Fatal("invalid construction executed CLI")
	}
}

func TestK8sHostAbsentCapturedPATHDoesNotSearchCurrentDirectory(t *testing.T) {
	f := newK8sHostFixture(t)
	cwd := t.TempDir()
	t.Chdir(cwd)
	if e := os.WriteFile(filepath.Join(cwd, "kubectl"), []byte("private rejected fixture"), 0700); e != nil {
		t.Fatal(e)
	}
	options := f.options
	options.Environment = []string{"HOME=" + options.Home}
	options.Locator = &k8s.ToolLocator{Home: &options.Home, SystemBins: []string{}}
	r, e := composeK8s(context.Background(), f.boot.store, auth.New(f.boot.store), authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}, f.boot.app.sessions, f.boot.app.eventBus, f.secrets, f.boot.app.usage.engine, options)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	out := call(t, r, "GET", "/api/v1/k8s/status", "", f.token, nil)
	status(t, out, 200)
	if f.executor.calls.Load() != 0 {
		t.Fatal("absent PATH became empty PATH/current-directory lookup", out.Body.String(), f.executor.calls.Load())
	}
}
