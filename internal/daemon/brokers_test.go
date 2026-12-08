package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/brokersrepo"
	"otto/internal/hostguard"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type composedBrokersFixture struct {
	boot      *bootFixture
	runtime   *brokersRuntime
	handler   http.Handler
	token     string
	secrets   secrets.SecretStore
	workspace string
}

func newComposedBrokersFixture(t *testing.T) *composedBrokersFixture {
	t.Helper()
	home := t.TempDir()
	secretStore := secrets.NewFileStore(filepath.Join(home, "private-broker-secrets"))
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Secrets = secretStore
	})
	root, token := seedAccount(t, f, "private-brokers-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Broker composition", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	runtime, e := composeBrokers(context.Background(), f.store, auth.New(f.store), authRoutePolicy{store: f.store, grants: f.app.grants}, f.options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runtime.Close)
	o := f.options.HostOptions
	o.Settings = decodedSettings{repo: settings.New(f.store)}
	guard := hostguard.New(o)
	return &composedBrokersFixture{f, runtime, guard.CORS(guard.Middleware(dispatchBrokers(f.app.handler, runtime))), token, secretStore, ws.ID}
}
func (f *composedBrokersFixture) create(t *testing.T, bootstrap, extra string) string {
	t.Helper()
	body := `{"name":"private broker","bootstrap_servers":` + brokerJSONQuote(bootstrap) + extra + `}`
	w := call(t, f.handler, "POST", "/api/v1/workspaces/"+f.workspace+"/brokers/clusters", body, f.token, nil)
	status(t, w, 201)
	return jsonBody(t, w)["id"].(string)
}
func brokerJSONQuote(s string) string { raw, _ := json.Marshal(s); return string(raw) }

func TestDaemonBrokersConcreteProfilesSecretsOpsAndLazySDK(t *testing.T) {
	f := newComposedBrokersFixture(t)
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	var connects atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			connects.Add(1)
			c.Close()
		}
	}()
	defer func() { listener.Close(); <-done }()
	list := "/api/v1/workspaces/" + f.workspace + "/brokers/clusters"
	status(t, call(t, f.handler, "GET", list, "", "", nil), 401)
	w := call(t, f.handler, "GET", list, "", f.token, nil)
	status(t, w, 200)
	if w.Body.String() != "[]" {
		t.Fatal(w.Body.String())
	}
	id := f.create(t, listener.Addr().String(), `,"security_protocol":"sasl_plaintext","sasl_username":"synthetic-user","sasl_password":"synthetic-password"`)
	path := "/api/v1/brokers/clusters/" + id
	row, e := brokersrepo.NewClusters(f.boot.store).Get(context.Background(), id)
	if e != nil || row.WorkspaceID != nil || row.SecretRef == nil {
		t.Fatal(row, e)
	}
	if value, ok, e := f.secrets.Get(*row.SecretRef); e != nil || !ok || value != "synthetic-password" {
		t.Fatal("shared credential store not reused", ok, e)
	}
	w = call(t, f.handler, "GET", path, "", f.token, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), "synthetic-password") || strings.Contains(w.Body.String(), "password_ref") {
		t.Fatal("credential leaked")
	}
	status(t, call(t, f.handler, "HEAD", path, "", f.token, nil), 200)
	status(t, call(t, f.handler, "PUT", path, `{}`, f.token, nil), 405)
	w = call(t, f.handler, "POST", path+"/lag-alerts", `{"topic":"orders","group_name":"g","threshold":10}`, f.token, nil)
	status(t, w, 201)
	alert := jsonBody(t, w)["id"].(string)
	w = call(t, f.handler, "GET", path+"/lag-alerts", "", f.token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), alert) {
		t.Fatal("actual Ops repository not mounted", w.Body.String())
	}
	status(t, call(t, f.handler, "DELETE", path+"/lag-alerts/"+alert, "", f.token, nil), 204)
	status(t, call(t, f.handler, "PATCH", path, `{"name":"changed","bootstrap_servers":`+brokerJSONQuote(listener.Addr().String())+`,"sasl_password":""}`, f.token, nil), 200)
	if _, ok, e := f.secrets.Get(*row.SecretRef); e != nil || ok {
		t.Fatal("shared credential clear failed", ok, e)
	}
	// No connectivity endpoint is called: constructors/profile/alert operations
	// must not eagerly connect even to this allocated private listener.
	time.Sleep(30 * time.Millisecond)
	if connects.Load() != 0 {
		t.Fatal("SDK was eagerly connected", connects.Load())
	}
	status(t, call(t, f.handler, "DELETE", path, "", f.token, nil), 204)
}
func TestDaemonBrokersSourceFeatureWorkspaceAndConfirmationGuards(t *testing.T) {
	f := newComposedBrokersFixture(t)
	id := f.create(t, "127.0.0.1:1", `,"environment":"prod"`)
	path := "/api/v1/brokers/clusters/" + id
	user, token := seedAccount(t, f.boot, "broker-feature-reader", false)
	grants := f.boot.app.grants
	status(t, call(t, f.handler, "GET", path, "", token, nil), 403)
	if e := grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.handler, "GET", path, "", token, nil), 200)
	// Source policy_for get means GET only: ordinary HEAD needs Edit.
	status(t, call(t, f.handler, "HEAD", path, "", token, nil), 403)
	for _, suffix := range []string{"/topics/stats", "/schema-registry/subjects/s/compatibility"} {
		w := call(t, f.handler, "POST", path+suffix, `{}`, token, nil)
		status(t, w, 403)
		if !strings.Contains(w.Body.String(), "requires database:edit") {
			t.Fatal(w.Body.String())
		}
	}
	// View reaches consume extraction. Test has a separate inner Editor gate,
	// whose Database-labelled denial proves the outer View exception passed.
	for _, suffix := range []string{"/test", "/topics/t/consume"} {
		body := `{`
		want := 400
		if suffix == "/test" {
			body = ""
			want = 403
		}
		response := call(t, f.handler, "POST", path+suffix, body, token, nil)
		status(t, response, want)
		if suffix == "/test" && !strings.Contains(response.Body.String(), "Database") {
			t.Fatal("connectivity outer feature tier changed", response.Body.String())
		}
	}
	if e := grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.Database, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.handler, "HEAD", path, "", token, nil), 200)
	w := call(t, f.handler, "POST", path+"/replay", `{"source_topic":"a","target_topic":"b","selector":{"type":"latest","count":0}}`, token, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "production") {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.handler, "POST", path+"/replay", `{"source_topic":"a","target_topic":"b","selector":{"type":"latest","count":0},"confirm":true}`, token, nil)
	status(t, w, 400)
	// A global feature grant does not manufacture membership in the path ws.
	status(t, call(t, f.handler, "GET", "/api/v1/workspaces/"+f.workspace+"/brokers/clusters", "", token, nil), 403)
}
func TestDaemonBrokersManagedReadonlyConsumeExceptionAndTokenClasses(t *testing.T) {
	f := newComposedBrokersFixture(t)
	id := f.create(t, "127.0.0.1:1", "")
	path := "/api/v1/brokers/clusters/" + id
	a, e := auth.New(f.boot.store).Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(f.boot.store).Get(context.Background(), f.workspace)
	if e != nil {
		t.Fatal(e)
	}
	session, e := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "readonly broker fixture", CWD: ws.RootPath, CreatedBy: a.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.boot.store).IssueSessionAPIToken(context.Background(), a.EffectiveUser.ID, session.ID)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.handler, "GET", path, "", managed, nil), 200)
	w := call(t, f.handler, "POST", path+"/test", "", managed, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.handler, "POST", path+"/topics/t/consume", `{`, managed, nil), 400)
	status(t, call(t, f.handler, "POST", path+"/lag-alerts", `{}`, managed, nil), 403)
	share, _, e := auth.New(f.boot.store).IssueShareToken(context.Background(), a.EffectiveUser.ID, session.ID, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.handler, "GET", path, "", share, nil), 403)
	mcp, e := auth.New(f.boot.store).IssueMCPToken(context.Background(), a.EffectiveUser.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.handler, "GET", path, "", mcp, nil), 403)
}

type brokerBlockingBody struct {
	entered  chan struct{}
	closed   chan struct{}
	once     sync.Once
	readOnce sync.Once
}

func (b *brokerBlockingBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *brokerBlockingBody) Close() error { b.once.Do(func() { close(b.closed) }); return nil }
func TestDaemonBrokersCloseInterruptsExtractionJoinsAndRetainsBorrowedStore(t *testing.T) {
	f := newComposedBrokersFixture(t)
	body := &brokerBlockingBody{entered: make(chan struct{}), closed: make(chan struct{})}
	r := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.workspace+"/brokers/clusters", nil)
	r.Body = body
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+f.token)
	done := make(chan struct{})
	go func() { defer close(done); f.runtime.serveHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("body extraction not admitted")
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("runtime did not interrupt/join admitted body")
	}
	select {
	case <-done:
	default:
		t.Fatal("Close returned before handler joined")
	}
	if e := f.boot.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("runtime closed borrowed Store", e)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/workspaces/"+f.workspace+"/brokers/clusters", "", f.token, nil), 503)
	select {
	case <-f.runtime.maintenanceDone:
	default:
		t.Fatal("maintenance loop not joined")
	}
	if _, e := f.runtime.service.GetRow(context.Background(), "none"); !errors.Is(e, net.ErrClosed) {
		t.Fatal("service was not closed after handler drain", e)
	}
	f.runtime.Close()
}
func TestDaemonBrokersConstructorRequiresSharedDependencies(t *testing.T) {
	f := newComposedBrokersFixture(t)
	if brokersReaperInterval != 5*time.Minute || brokersIdleTimeout != 30*time.Minute {
		t.Fatal("source reaper cadence changed")
	}
	policy := authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}
	tokens := auth.New(f.boot.store)
	if r, e := composeBrokers(nil, f.boot.store, tokens, policy, f.boot.options); e == nil {
		r.Close()
		t.Fatal("nil lifetime accepted")
	}
	if r, e := composeBrokers(context.Background(), f.boot.store, tokens, authRoutePolicy{store: f.boot.store}, f.boot.options); e == nil {
		r.Close()
		t.Fatal("missing actual grants accepted")
	}
	o := f.boot.options
	o.Secrets = nil
	if r, e := composeBrokers(context.Background(), f.boot.store, tokens, policy, o); e == nil {
		r.Close()
		t.Fatal("second implicit credential store could be created")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := composeBrokers(ctx, f.boot.store, tokens, policy, f.boot.options); e == nil {
		r.Close()
		t.Fatal("cancelled construction accepted")
	}
}

func TestDaemonBrokersCloseCancelsActualPendingSDKTransport(t *testing.T) {
	f := newComposedBrokersFixture(t)
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	started, peerDone := make(chan struct{}), make(chan struct{})
	var peerMu sync.Mutex
	var accepted net.Conn
	go func() {
		defer close(peerDone)
		c, e := listener.Accept()
		if e != nil {
			return
		}
		peerMu.Lock()
		accepted = c
		peerMu.Unlock()
		defer c.Close()
		var first [1]byte
		if _, e = io.ReadFull(c, first[:]); e != nil {
			return
		}
		close(started)
		_, _ = io.Copy(io.Discard, c)
	}()
	defer func() {
		listener.Close()
		peerMu.Lock()
		if accepted != nil {
			accepted.Close()
		}
		peerMu.Unlock()
		<-peerDone
	}()
	id := f.create(t, listener.Addr().String(), "")
	// This is an actual lazy SDK handshake against an owned silent TCP peer,
	// not a Kafka server or canned successful metadata/service implementation.
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- call(t, f.handler, "POST", "/api/v1/brokers/clusters/"+id+"/test", "", f.token, nil) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("actual SDK never reached private transport")
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("shutdown retained actual stalled SDK transport")
	}
	select {
	case <-peerDone:
	case <-time.After(time.Second):
		t.Fatal("owned upstream connection remained open")
	}
	select {
	case response := <-done:
		if strings.Contains(response.Body.String(), `"ok":true`) {
			t.Fatal("silent peer became successful broker", response.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("admitted connectivity request did not join")
	}
	if e = f.boot.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed state closed with broker transport", e)
	}
}

func TestDaemonBrokersRejectsTypedNilSecretDependency(t *testing.T) {
	f := newComposedBrokersFixture(t)
	options := f.boot.options
	var missing *secrets.FileStore
	options.Secrets = missing
	runtime, err := composeBrokers(context.Background(), f.boot.store, auth.New(f.boot.store), authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}, options)
	if runtime != nil {
		defer runtime.Close()
	}
	if err == nil {
		t.Fatal("typed-nil borrowed secret store accepted as actual credential dependency")
	}
}
