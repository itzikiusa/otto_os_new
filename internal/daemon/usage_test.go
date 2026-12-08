package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/usage"
	"otto/internal/usage/tailer"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type usageHostWatch struct {
	done chan struct{}
	once sync.Once
}

func (w *usageHostWatch) EnsureRoots([]string) {}
func (w *usageHostWatch) Close() error         { w.once.Do(func() { close(w.done) }); return nil }

type usageHostClock struct{}

func (usageHostClock) Wait(ctx context.Context, _ uint64) bool { <-ctx.Done(); return false }

type usageHostFixture struct {
	ctx     context.Context
	store   *state.Store
	tokens  *auth.Repo
	manager *sessionmanager.Manager
	bus     *events.Bus
	policy  authRoutePolicy
	opts    usageHostOptions
	owner   identity.User
	session sessionmodel.Session
	token   string
	watches atomic.Int32
	watch   *usageHostWatch
	locates atomic.Int32
}

func newUsageHostFixture(t *testing.T) *usageHostFixture {
	t.Helper()
	ctx := context.Background()
	s, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	owner, e := identity.New(s).Create(ctx, "usage-host-owner", "fixture", "Owner", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(s).Create(ctx, "Usage fixture", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	repo := sessionsrepo.New(s)
	row, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: owner.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "private", CWD: ws.RootPath, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	tokens := auth.New(s)
	token, e := tokens.Issue(ctx, owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	home := t.TempDir()
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { listener.Close() })
	origin := "http://" + listener.Addr().String()
	f := &usageHostFixture{ctx: ctx, store: s, tokens: tokens, bus: bus, owner: owner, session: row, token: token, policy: authRoutePolicy{store: s, grants: access.NewGrantsRepo(s)}}
	f.manager = sessionmanager.New(repo, bus, nil, sessionmanager.Options{Home: home, DataDir: t.TempDir(), IngestBase: origin, Isolated: true})
	f.watch = &usageHostWatch{done: make(chan struct{})}
	f.opts = usageHostOptions{Home: home, APIOrigin: origin, Roots: transcript.RootsEnv{}, Engine: usage.EngineOptions{Locate: func(*string) (string, error) { f.locates.Add(1); return "", nil }}, WatchFactory: func(func(tailer.WatchBatch)) (tailer.WatchStream, error) { f.watches.Add(1); return f.watch, nil }, Clock: usageHostClock{}}
	return f
}
func (f *usageHostFixture) compose(t *testing.T) *usageRuntime {
	t.Helper()
	r, e := composeUsage(f.ctx, f.store, f.tokens, f.policy, f.manager, f.bus, f.opts)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return r
}
func usageHostRequest(h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestUsageHostRealCompositionDefaultsMethodsAndBorrowedClose(t *testing.T) {
	f := newUsageHostFixture(t)
	r := f.compose(t)
	h := dispatchUsage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) }), r)
	w := usageHostRequest(h, "GET", "/api/v1/usage/status", "", f.token)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		m, p string
		code int
	}{{"GET", "/api/v1/usage/status", 401}, {"POST", "/api/v1/usage/status", 405}, {"GET", "/api/v1/not-usage", 418}, {"GET", "/api/v1/usage/missing", 418}} {
		w := usageHostRequest(h, tc.m, tc.p, "", "")
		if w.Code != tc.code {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	if w := usageHostRequest(h, "POST", "/api/v1/ingest/usage", "{}", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := usageHostRequest(h, "POST", "/api/v1/ingest/usage", "{", ""); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	r.Close()
	if w := usageHostRequest(h, "GET", "/api/v1/usage/status", "", f.token); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := f.store.Reader.PingContext(f.ctx); e != nil {
		t.Fatal(e)
	}
	if _, e := f.manager.Get(f.ctx, f.session.ID); e != nil {
		t.Fatal(e)
	}
	if f.watches.Load() > 0 {
		select {
		case <-f.watch.done:
		default:
			t.Fatal("watch not joined")
		}
	}
}
func TestUsageHostGuardSourceOrdering(t *testing.T) {
	f := newUsageHostFixture(t)
	r := f.compose(t)
	h := dispatchUsage(http.NotFoundHandler(), r)
	agent, _, e := f.tokens.IssueSessionAPIToken(f.ctx, f.owner.ID, f.session.ID)
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := f.tokens.IssueMCPToken(f.ctx, f.owner.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := f.tokens.IssueShareToken(f.ctx, f.owner.ID, f.session.ID, auth.Editor, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	otp, _, _, e := f.tokens.IssueShareOTPToken(f.ctx, f.owner.ID, f.session.ID, auth.Editor, 3600, nil, "fixture@example.test")
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ token, method, path, body, want string }{{mcp, "PUT", "/usage/config", "{", "mcp-restricted token"}, {share, "PUT", "/usage/config", "{", "cannot administer Otto"}, {otp, "GET", "/usage/status", "", "email-OTP verification"}, {share, "GET", "/sessions/" + f.session.ID + "/usage", "", "share token is scoped"}, {agent, "PUT", "/usage/config", "{", "cannot administer Otto"}, {agent, "POST", "/usage/forecast", "{", "Failed to parse"}} {
		w := usageHostRequest(h, tc.method, "/api/v1"+tc.path, tc.body, tc.token)
		code := 403
		if strings.HasPrefix(tc.want, "Failed to parse") {
			code = 400
		}
		if w.Code != code || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
	if _, e = f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, f.session.ID); e != nil {
		t.Fatal(e)
	}
	w := usageHostRequest(h, "POST", "/api/v1/usage/forecast", "{", agent)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = usageHostRequest(h, "GET", "/api/v1/usage/status", "", agent)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestUsageHostValidationAndStartupFailureDoNotActivate(t *testing.T) {
	f := newUsageHostFixture(t)
	// The constructor guards direct host composition too, after the caller owns
	// SQLite, and before engine lookup/watch/journal side effects.
	owned, e := ownedStateDirectory(f.ctx, f.store)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(owned, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte(`{"validation_only":true}`), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := composeUsage(f.ctx, f.store, f.tokens, f.policy, f.manager, f.bus, f.opts); e == nil || r != nil {
		t.Fatal(r, e)
	}
	if f.locates.Load() != 0 || f.watches.Load() != 0 {
		t.Fatal(f.locates.Load(), f.watches.Load())
	}
	if _, e = os.Stat(filepath.Join(owned, "usage-ingestion.sqlite3")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	other := newUsageHostFixture(t)
	if e = settings.New(other.store).Put(other.ctx, "usage", json.RawMessage(`"valid but incompatible"`)); e != nil {
		t.Fatal(e)
	}
	if _, e = other.store.Writer.Exec(`UPDATE settings SET value_json='{bad' WHERE key='usage'`); e != nil {
		t.Fatal(e)
	}
	if r, e := composeUsage(other.ctx, other.store, other.tokens, other.policy, other.manager, other.bus, other.opts); e == nil || r != nil || !strings.Contains(e.Error(), "read usage setting") {
		t.Fatal(r, e)
	}
	if other.locates.Load() != 0 || other.watches.Load() != 0 {
		t.Fatal(other.locates.Load(), other.watches.Load())
	}
}

type usageHostPeerProcess struct{ stopped atomic.Bool }

func (p *usageHostPeerProcess) PID() int                   { return 424242 }
func (p *usageHostPeerProcess) Alive() bool                { return !p.stopped.Load() }
func (p *usageHostPeerProcess) Stop(context.Context) error { p.stopped.Store(true); return nil }

type usageHostPeerStarter struct {
	endpoint string
	process  *usageHostPeerProcess
}

func (s usageHostPeerStarter) Start(context.Context, string, string) (usage.Process, string, error) {
	return s.process, s.endpoint, nil
}

type usageBlockingWriter struct {
	*httptest.ResponseRecorder
	entered, release chan struct{}
	once             sync.Once
}

func (w *usageBlockingWriter) Write(raw []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return w.ResponseRecorder.Write(raw)
}
func TestUsageHostCloseCancelsAndJoinsHTTPBeforeEngine(t *testing.T) {
	f := newUsageHostFixture(t)
	entered := make(chan struct{})
	var once sync.Once
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(string(raw), "SELECT version()") {
			once.Do(func() { close(entered) })
			<-r.Context().Done()
			return
		}
	}))
	defer peer.Close()
	p := &usageHostPeerProcess{}
	f.opts.Engine = usage.EngineOptions{Locate: func(*string) (string, error) { return "private-http-peer", nil }, ClickHouse: usage.ClickHouseOptions{Starter: usageHostPeerStarter{peer.URL, p}}}
	r := f.compose(t)
	if e := r.engine.WaitReady(f.ctx); e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("GET", "/api/v1/usage/status", nil)
	req.Header.Set("Authorization", "Bearer "+f.token)
	writer := &usageBlockingWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), release: make(chan struct{})}
	requestDone := make(chan struct{})
	go func() { r.ServeHTTP(writer, req); close(requestDone) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("actual status did not reach private peer")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case <-writer.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not cancel admitted HTTP query")
	}
	if p.stopped.Load() {
		t.Fatal("engine stopped before HTTP response joined")
	}
	select {
	case e := <-closed:
		t.Fatal("Close skipped accepted HTTP join", e)
	default:
	}
	w := usageHostRequest(r, "GET", "/api/v1/usage/status", "", f.token)
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	close(writer.release)
	select {
	case <-requestDone:
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP not joined")
	}
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close not joined")
	}
	if !p.stopped.Load() {
		t.Fatal("owned engine survived Close")
	}
	if e := f.store.Reader.PingContext(f.ctx); e != nil {
		t.Fatal(e)
	}
	if _, e := f.manager.Get(f.ctx, f.session.ID); e != nil {
		t.Fatal(e)
	}
}
func TestUsageHostRequiredCapturedFactsAndCanceledBoot(t *testing.T) {
	f := newUsageHostFixture(t)
	for _, origin := range []string{"", "http://127.0.0.1", "http://127.0.0.1:0", "http://remote.example:7700", "https://127.0.0.1:7700", "http://127.0.0.1:7700/api/v1"} {
		o := f.opts
		o.APIOrigin = origin
		if r, e := composeUsage(f.ctx, f.store, f.tokens, f.policy, f.manager, f.bus, o); e == nil || r != nil {
			t.Fatal(origin, r, e)
		}
	}
	o := f.opts
	o.Home = ""
	if r, e := composeUsage(f.ctx, f.store, f.tokens, f.policy, f.manager, f.bus, o); e == nil || r != nil {
		t.Fatal(r, e)
	}
	c, cancel := context.WithCancel(f.ctx)
	cancel()
	if r, e := composeUsage(c, f.store, f.tokens, f.policy, f.manager, f.bus, f.opts); e == nil || r != nil {
		t.Fatal(r, e)
	}
	if f.locates.Load() != 0 || f.watches.Load() != 0 {
		t.Fatal(f.locates.Load(), f.watches.Load())
	}
}
func TestUsageHostRealGrantsAndNonrootScope(t *testing.T) {
	f := newUsageHostFixture(t)
	r := f.compose(t)
	member, e := identity.New(f.store).Create(f.ctx, "usage-granted-member", "fixture", "Member", false)
	if e != nil {
		t.Fatal(e)
	}
	token, e := f.tokens.Issue(f.ctx, member.ID)
	if e != nil {
		t.Fatal(e)
	}
	w := usageHostRequest(r, "GET", "/api/v1/usage/status", "", token)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires usage:view") {
		t.Fatal(w.Code, w.Body.String())
	}
	grants := access.NewGrantsRepo(f.store)
	if e = grants.SetGrants(f.ctx, member.ID, []access.Grant{{Feature: access.Usage, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w = usageHostRequest(r, "GET", "/api/v1/usage/status", "", token)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"data_dir":""`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = usageHostRequest(r, "GET", "/api/v1/usage/summary?otto_only=false", "", token)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"scope":"own"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = usageHostRequest(r, "PUT", "/api/v1/usage/config", "{", token)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires usage:admin") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = grants.SetGrants(f.ctx, member.ID, []access.Grant{{Feature: access.Usage, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	w = usageHostRequest(r, "PUT", "/api/v1/usage/config", "{", token)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = usageHostRequest(r, "GET", "/api/v1/usage/metrics", "", token)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires root") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestUsageHostManagerIngestTokenIsBearerExemptAndDelivered(t *testing.T) {
	f := newUsageHostFixture(t)
	var mu sync.Mutex
	var delivered []usage.Event
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT INTO usage_events FORMAT") {
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				var row usage.Event
				if e := json.Unmarshal([]byte(line), &row); e != nil {
					t.Error(e)
				}
				mu.Lock()
				delivered = append(delivered, row)
				mu.Unlock()
			}
		}
	}))
	defer peer.Close()
	p := &usageHostPeerProcess{}
	f.opts.Engine = usage.EngineOptions{Locate: func(*string) (string, error) { return "private-http-peer", nil }, ClickHouse: usage.ClickHouseOptions{Starter: usageHostPeerStarter{peer.URL, p}}}
	r := f.compose(t)
	if e := r.engine.WaitReady(f.ctx); e != nil {
		t.Fatal(e)
	}
	ingest, e := f.manager.MintIngestToken(f.session.ID)
	if e != nil {
		t.Fatal(e)
	}
	h := dispatchUsage(http.NotFoundHandler(), r)
	send := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/v1/ingest/usage", strings.NewReader(`{"model":"private-model","input_tokens":11,"output_tokens":7,"cost_usd":2.5}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer deliberately-invalid-user-token")
		req.Header.Set("X-Otto-Session", f.session.ID)
		req.Header.Set("X-Otto-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := send("wrong"); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if r.engine.PendingLegacy() != 0 {
		t.Fatal("invalid ingest token recorded")
	}
	if w := send(ingest); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if !r.engine.FlushLegacy(f.ctx, true) {
		t.Fatal("actual writer did not flush")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(delivered) != 1 {
		t.Fatal(delivered)
	}
	row := delivered[0]
	if row.SessionID != f.session.ID || row.WorkspaceID != f.session.WorkspaceID || row.Provider != "claude" || row.Model != "private-model" || row.Kind != "completion" || row.InputTokens != 11 || row.OutputTokens != 7 || row.CostUSD != 2.5 || row.Origin != "ingest" {
		t.Fatal(row)
	}
	if r.origin != f.opts.APIOrigin {
		t.Fatal("captured callback origin replaced")
	}
}
