package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/browser"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/sqlast"
)

// An in-process protocol fixture, not evidence about native HTML parsing.
type browserHostParser struct{ calls atomic.Int32 }

func (p *browserHostParser) ExtractHTML(ctx context.Context, s string) (sqlast.HTMLExtract, error) {
	p.calls.Add(1)
	return sqlast.HTMLExtract{Title: "Private", Markdown: "fixture"}, ctx.Err()
}
func (p *browserHostParser) SelectHTML(ctx context.Context, s, q string) ([]sqlast.HTMLMatch, error) {
	p.calls.Add(1)
	if q == "[" {
		return nil, &sqlast.HTMLSelectorError{Message: "bad selector"}
	}
	return []sqlast.HTMLMatch{}, ctx.Err()
}
func (p *browserHostParser) CheckHTMLSelector(ctx context.Context, q string) error {
	p.calls.Add(1)
	if q == "[" {
		return &sqlast.HTMLSelectorError{Message: "invalid selector"}
	}
	return ctx.Err()
}
func (p *browserHostParser) MarkdownHTML(ctx context.Context, s string) (string, error) {
	return "fixture", ctx.Err()
}

type browserHostDNS struct{}

func (browserHostDNS) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
}

type browserHostFixture struct {
	*notificationHostFixture
	options browserHostOptions
	policy  authRoutePolicy
	secrets *secrets.FileStore
	hits    atomic.Int32
}

func newBrowserHostFixture(t *testing.T, serve http.HandlerFunc) *browserHostFixture {
	t.Helper()
	f := &browserHostFixture{notificationHostFixture: newNotificationHostFixture(t)}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		if serve != nil {
			serve(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<p>private</p>")
	}))
	t.Cleanup(peer.Close)
	guard := &netguard.Guard{Resolver: browserHostDNS{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, n, peer.Listener.Addr().String())
	}}
	missing := filepath.Join(t.TempDir(), "absent-lightpanda")
	f.options = browserHostOptions{Home: t.TempDir(), Environment: []string{}, FixedBins: []string{}, ConfiguredBinary: &missing, Parser: new(browserHostParser), Guard: guard}
	f.policy = authRoutePolicy{store: f.store, grants: access.NewGrantsRepo(f.store)}
	f.secrets = secrets.NewFileStore(t.TempDir())
	return f
}
func (f *browserHostFixture) compose(t *testing.T, parent context.Context) *browserRuntime {
	t.Helper()
	r, e := composeBrowser(parent, f.store, f.tokens, f.policy, f.bus, f.secrets, f.options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return r
}
func (f *browserHostFixture) call(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, f.request(method, path, body))
	return w
}
func TestBrowserHostLazyActualCRUDAndReader(t *testing.T) {
	f := newBrowserHostFixture(t, nil)
	r := f.compose(t, context.Background())
	if f.hits.Load() != 0 || f.options.Parser.(*browserHostParser).calls.Load() != 0 {
		t.Fatal("composition performed navigation/parser work")
	}
	h := dispatchBrowser(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	w := f.call(h, "POST", "/api/v1/workspaces/w/browser/tabs", `{"url":"http://fixture.test/","title":"Supplied"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var tab browser.Tab
	if e := json.Unmarshal(w.Body.Bytes(), &tab); e != nil {
		t.Fatal(e)
	}
	if f.hits.Load() != 0 {
		t.Fatal("supplied title fetched")
	}
	w = f.call(h, "GET", "/api/v1/workspaces/w/browser/page?url=http%3A%2F%2Ffixture.test%2F", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"engine":"fallback"`) || !strings.Contains(w.Body.String(), `"degraded":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call(h, "GET", "/api/v1/workspaces/w/browser/page?url=http%3A%2F%2Ffixture.test%2F%23fragment", "")
	if w.Code != 200 || f.hits.Load() != 1 {
		t.Fatal("shared cache not used", w.Code, f.hits.Load())
	}
	w = f.call(h, "GET", "/api/v1/workspaces/w/browser/query?url=http%3A%2F%2Ffixture.test%2Fnew&selector=%5B", "")
	if w.Code != 400 || f.hits.Load() != 1 {
		t.Fatal("invalid CSS navigated", w.Code, w.Body.String(), f.hits.Load())
	}
	for _, tc := range []struct {
		m, p   string
		status int
	}{{"HEAD", "/api/v1/workspaces/w/browser/tabs", 200}, {"PUT", "/api/v1/browser/tabs/" + tab.ID, 405}, {"GET", "/api/v1/browser/tabs/" + tab.ID, 405}, {"POST", "/api/v1/workspaces/w/browser/login", 418}, {"GET", "/browser/proxy", 418}, {"GET", "/api/v1/workspaces/w/browser/tabs/", 418}} {
		w = f.call(h, tc.m, tc.p, "")
		if w.Code != tc.status || (tc.m == "HEAD" && w.Body.Len() != 0) {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	w = f.call(h, "POST", "/api/v1/workspaces/w/browser/credentials", `{"domain":"fixture.test","username":"private","password":"fixture-only"}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), "fixture-only") {
		t.Fatal(w.Code, w.Body.String())
	}
	var credential browser.Credential
	if e := json.Unmarshal(w.Body.Bytes(), &credential); e != nil {
		t.Fatal(e)
	}
	if value, ok, e := f.secrets.Get(credential.KeychainRef); e != nil || !ok || value != "fixture-only" {
		t.Fatal(ok, e)
	}
	if e := r.Close(); e != nil {
		t.Fatal(e)
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("closed borrowed Store", e)
	}
	if _, e := f.tokens.Authenticate(context.Background(), f.token); e != nil {
		t.Fatal("closed borrowed auth", e)
	}
	if _, _, e := f.secrets.Get(credential.KeychainRef); e != nil {
		t.Fatal("closed borrowed secrets", e)
	}
}
func TestBrowserHostRealAuthorizationAndClosedBodyUntouched(t *testing.T) {
	f := newBrowserHostFixture(t, nil)
	r := f.compose(t, context.Background())
	request := f.request("POST", "/api/v1/browser/credentials/missing/reveal", `{"confirm":true}`)
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	a.Scope = &auth.SessionScope{SessionID: "s", Role: auth.Editor}
	request = request.WithContext(context.WithValue(request.Context(), resolvedFeatureKey{}, a))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, request)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "cannot reveal or mint credentials") {
		t.Fatal(w.Code, w.Body.String())
	}
	a.Scope = nil
	sid := "missing-managed-row"
	a.ManagedSessionID = &sid
	request = f.request("POST", "/api/v1/workspaces/w/browser/tabs", `{"url":"http://fixture.test"}`)
	request = request.WithContext(context.WithValue(request.Context(), resolvedFeatureKey{}, a))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, request)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal(w.Code, w.Body.String())
	}
	r.Close()
	body := newNotificationHostBody()
	defer body.Close()
	request = f.request("POST", "/api/v1/workspaces/w/browser/tabs", "")
	request.Body = body
	w = httptest.NewRecorder()
	r.ServeHTTP(w, request)
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	untouchedNotificationHostBody(t, body)
}
func TestBrowserHostCloseInterruptsOriginalBodyAndJoinsCallback(t *testing.T) {
	f := newBrowserHostFixture(t, nil)
	r := f.compose(t, context.Background())
	deadline := new(atomic.Bool)
	body := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: deadline}
	defer body.notificationHostBody.Close()
	defer func() {
		select {
		case <-body.mayReturn:
		default:
			close(body.mayReturn)
		}
	}()
	request := f.request("POST", "/api/v1/workspaces/w/browser/tabs", "")
	request.Body = body
	request.Header.Set("Content-Type", "application/json")
	original := r.handler
	var substitute atomic.Bool
	r.handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		req.Body = notificationWrappedBody{req.Body, &substitute}
		original.ServeHTTP(w, req)
	})
	writer := &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: deadline, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); r.ServeHTTP(writer, request) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("body did not enter")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case <-body.started:
	case <-time.After(3 * time.Second):
		t.Fatal("body close not started")
	}
	if body.beforeDeadline.Load() || substitute.Load() {
		t.Fatal("original transport interruption order wrong")
	}
	select {
	case <-closed:
		t.Fatal("Close did not join original body callback")
	case <-time.After(30 * time.Millisecond):
	}
	close(body.mayReturn)
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close hung")
	}
	<-handled
}
func TestBrowserHostCloseCancelsPrivateFetchAndBorrowsParser(t *testing.T) {
	entered, done := make(chan struct{}), make(chan struct{})
	f := newBrowserHostFixture(t, func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<p>")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(done)
	})
	r := f.compose(t, context.Background())
	handled := make(chan struct{})
	go func() {
		defer close(handled)
		f.call(r, "GET", "/api/v1/workspaces/w/browser/page?url=http%3A%2F%2Ffixture.test%2F", "")
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("private fetch did not start")
	}
	if e := r.Close(); e != nil {
		t.Fatal(e)
	}
	select {
	case <-handled:
	case <-time.After(3 * time.Second):
		t.Fatal("handler not joined")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("fetch not canceled")
	}
	if _, e := f.options.Parser.ExtractHTML(context.Background(), "x"); e != nil {
		t.Fatal("borrowed parser closed", e)
	}
}
func TestBrowserHostMarkerAndRequiredDependenciesBeforeActivation(t *testing.T) {
	f := newBrowserHostFixture(t, nil)
	if e := os.WriteFile(filepath.Join(f.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	r, e := composeBrowser(context.Background(), f.store, f.tokens, f.policy, f.bus, f.secrets, f.options)
	if r != nil || e == nil || !strings.Contains(e.Error(), "validation-only") {
		t.Fatal(r, e)
	}
	if f.hits.Load() != 0 || f.options.Parser.(*browserHostParser).calls.Load() != 0 {
		t.Fatal("marker activated browser")
	}
	f = newBrowserHostFixture(t, nil)
	for _, change := range []func(*browserHostOptions){func(o *browserHostOptions) { o.Home = "" }, func(o *browserHostOptions) { o.Parser = nil }, func(o *browserHostOptions) { o.Guard = nil }, func(o *browserHostOptions) { o.Environment = nil }} {
		o := f.options
		change(&o)
		if r, e := composeBrowser(context.Background(), f.store, f.tokens, f.policy, f.bus, f.secrets, o); e == nil || r != nil {
			t.Fatal("accepted missing required dependency", r, e)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := composeBrowser(ctx, f.store, f.tokens, f.policy, f.bus, f.secrets, f.options); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestBrowserHostActualFeatureAndWorkspaceAuthority(t *testing.T) {
	f := newBrowserHostFixture(t, nil)
	r := f.compose(t, context.Background())
	user, e := identity.New(f.store).Create(context.Background(), "browser-unprivileged", "fixture-hash", "Private", false)
	if e != nil {
		t.Fatal(e)
	}
	token, e := f.tokens.Issue(context.Background(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	call := func() *httptest.ResponseRecorder {
		req := f.request("GET", "/api/v1/workspaces/w/browser/tabs", "")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	w := call()
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires browser:view") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = access.NewGrantsRepo(f.store).SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.Browser, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w = call()
	if w.Code != 403 || !strings.Contains(w.Body.String(), "not a member") {
		t.Fatal(w.Code, w.Body.String())
	}
	if f.hits.Load() != 0 {
		t.Fatal("authority failure fetched")
	}
}
func TestBrowserHostBorrowedActualSQLClientRemainsLazyAndUsable(t *testing.T) {
	f := newBrowserHostFixture(t, nil)
	var starts atomic.Int32
	expected := errors.New("private worker starter deliberately unavailable")
	parser, e := sqlast.NewClient(sqlast.ClientOptions{Executable: filepath.Join(t.TempDir(), "never-executed-worker"), RequestTimeout: time.Second, IdleTimeout: time.Second, QueueCapacity: 1, Start: func(context.Context, string) (sqlast.Worker, error) { starts.Add(1); return nil, expected }})
	if e != nil {
		t.Fatal(e)
	}
	defer parser.Close()
	f.options.Parser = parser
	r := f.compose(t, context.Background())
	if starts.Load() != 0 {
		t.Fatal("composition started borrowed worker")
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if starts.Load() != 0 {
		t.Fatal("Close started borrowed worker")
	}
	e = parser.CheckHTMLSelector(context.Background(), "p")
	if e == nil || errors.Is(e, sqlast.ErrClosed) || starts.Load() != 1 {
		t.Fatal("browser closed borrowed SQL owner", e, starts.Load())
	}
}
func TestBrowserHostParentAndCallerCancelInterruptBody(t *testing.T) {
	for _, caller := range []bool{false, true} {
		t.Run(map[bool]string{false: "parent", true: "caller"}[caller], func(t *testing.T) {
			f := newBrowserHostFixture(t, nil)
			parent, cancelParent := context.WithCancel(context.Background())
			defer cancelParent()
			r := f.compose(t, parent)
			body := newNotificationHostBody()
			defer body.Close()
			req := f.request("POST", "/api/v1/workspaces/w/browser/tabs", "")
			req.Header.Set("Content-Type", "application/json")
			req.Body = body
			callerCtx, cancelCaller := context.WithCancel(req.Context())
			defer cancelCaller()
			req = req.WithContext(callerCtx)
			done := make(chan struct{})
			go func() { defer close(done); r.ServeHTTP(httptest.NewRecorder(), req) }()
			select {
			case <-body.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("body not entered")
			}
			if caller {
				cancelCaller()
			} else {
				cancelParent()
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("cancellation did not interrupt and join")
			}
			if body.closes.Load() != 1 {
				t.Fatal("original body close count", body.closes.Load())
			}
		})
	}
}
