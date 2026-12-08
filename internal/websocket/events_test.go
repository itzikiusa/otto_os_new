package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
)

type fakeAuthenticator struct {
	mu       sync.Mutex
	resolved auth.Context
	err      error
	calls    atomic.Int32
}

func (a *fakeAuthenticator) Authenticate(_ context.Context, token string) (auth.Context, error) {
	a.calls.Add(1)
	a.mu.Lock()
	defer a.mu.Unlock()
	if token != "valid" {
		return auth.Context{}, core.Error{Kind: core.Unauthorized}
	}
	return a.resolved, a.err
}
func (a *fakeAuthenticator) setError(e error) { a.mu.Lock(); a.err = e; a.mu.Unlock() }

type fakeRoles struct {
	mu      sync.Mutex
	allowed map[auth.Role]bool
	calls   map[auth.Role]int
}

func (r *fakeRoles) Check(_ context.Context, _ identity.User, _ string, role auth.Role) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls[role]++
	if r.allowed[role] {
		return nil
	}
	return core.Error{Kind: core.Forbidden}
}

type fakeOwners struct {
	owner *string
	calls int
}

func (o *fakeOwners) SessionOwner(context.Context, string) (*string, error) {
	o.calls++
	return o.owner, nil
}
func fixture(t *testing.T) (*fakeAuthenticator, *events.Bus, *httptest.Server, *Events) {
	t.Helper()
	u := identity.User{ID: "person"}
	a := &fakeAuthenticator{resolved: auth.Context{RealUser: u, EffectiveUser: u}}
	b, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	roles := &fakeRoles{allowed: map[auth.Role]bool{auth.Viewer: true}, calls: map[auth.Role]int{}}
	owner := "person"
	h, e := NewEvents(EventsConfig{Authenticator: a, Roles: roles, Owners: &fakeOwners{owner: &owner}, Bus: b, BootID: "boot-fixture", RevocationGeneration: func() uint64 { return 0 }})
	if e != nil {
		t.Fatal(e)
	}
	s := httptest.NewServer(h)
	t.Cleanup(func() { b.Close(); s.Close() })
	return a, b, s, h
}
func dial(t *testing.T, s *httptest.Server) *ws.Conn {
	t.Helper()
	d := ws.Dialer{Subprotocols: []string{"otto-bearer", "valid"}}
	c, _, e := d.Dial("ws"+strings.TrimPrefix(s.URL, "http")+"/ws/events", nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { c.Close() })
	if c.Subprotocol() != "otto-bearer" {
		t.Fatal(c.Subprotocol())
	}
	return c
}
func readObject(t *testing.T, c *ws.Conn) map[string]any {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, raw, e := c.ReadMessage()
	if e != nil {
		t.Fatal(e)
	}
	var o map[string]any
	if e = json.Unmarshal(raw, &o); e != nil {
		t.Fatal(e)
	}
	return o
}
func TestEventUpgradeCredentialBoundaries(t *testing.T) {
	a, _, s, _ := fixture(t)
	for _, tt := range []struct {
		header, query string
		scope         bool
		mcp           bool
		err           error
		want          int
	}{{"", "?token=valid", false, false, nil, 401}, {"valid, otto-bearer", "", false, false, nil, 401}, {"otto-bearer, valid", "", true, false, nil, 403}, {"otto-bearer, valid", "", false, true, nil, 403}, {"otto-bearer, valid", "", false, false, core.Error{Kind: core.Internal, Detail: "down"}, 401}} {
		a.mu.Lock()
		a.resolved.Scope = nil
		if tt.scope {
			a.resolved.Scope = &auth.SessionScope{SessionID: "s"}
		}
		a.resolved.MCPOnly = tt.mcp
		a.err = tt.err
		a.mu.Unlock()
		req, _ := http.NewRequest("GET", s.URL+"/ws/events"+tt.query, nil)
		req.Header.Set("Sec-WebSocket-Protocol", tt.header)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		if resp.StatusCode != tt.want {
			t.Fatalf("%+v: %d", tt, resp.StatusCode)
		}
	}
}
func TestEventWireSubscribeSortClearAndFilter(t *testing.T) {
	_, b, s, _ := fixture(t)
	c := dial(t, s)
	c.WriteMessage(ws.TextMessage, []byte(`{"type":"subscribe","topics":["notice","notice","unknown"]}`))
	o := readObject(t, c)
	if o["type"] != "subscribe_ack" || o["boot_id"] != "boot-fixture" || len(o["topics"].([]any)) != 2 {
		t.Fatal(o)
	}
	b.Publish(events.UsageMetricsTick{})
	b.Publish(events.Notice{Title: "one"})
	if o = readObject(t, c); o["type"] != "notice" {
		t.Fatal(o)
	}
	c.WriteMessage(ws.TextMessage, []byte(`{"type":"subscribe","topics":[]}`))
	if o = readObject(t, c); o["topics"] != nil {
		t.Fatal(o)
	}
	b.Publish(events.UsageMetricsTick{})
	if o = readObject(t, c); o["type"] != "usage_metrics_tick" {
		t.Fatal(o)
	}
}
func TestSubscribeSerdeBoundaries(t *testing.T) {
	for _, raw := range []string{`{"type":"subscribe","topics":null}`, `{"type":"subscribe","topics":[null]}`, `{"type":"subscribe","topics":[],"topics":[]}`, `{"type":"subscribe","topics":[""]}`, `{"type":"subscribe","topics":["` + strings.Repeat("é", 33) + `"]}`, `{"type":"subscribe","topics":[]} true`} {
		if _, ok := parseSubscribe(raw); ok {
			t.Fatalf("accepted %s", raw)
		}
	}
	f, ok := parseSubscribe(`{"unknown":1,"type":"subscribe","topics":["future"]}`)
	if !ok || !f["future"] {
		t.Fatal(f, ok)
	}
}
func TestEventSessionViewerBeforeOwnerAndStrictPersonalRoot(t *testing.T) {
	person := identity.User{ID: "person"}
	owner := "person"
	roles := &fakeRoles{allowed: map[auth.Role]bool{}, calls: map[auth.Role]int{}}
	owners := &fakeOwners{owner: &owner}
	cache := newAuthCaches(time.Now())
	cfg := EventsConfig{Roles: roles, Owners: owners}
	if allowed(context.Background(), cfg, person, events.SessionRemoved{SessionID: "s", WorkspaceID: "w"}, cache) {
		t.Fatal("nonmember owner received event")
	}
	if owners.calls != 0 {
		t.Fatal("owner queried before membership")
	}
	root := identity.User{ID: "root", IsRoot: true}
	if allowed(context.Background(), cfg, root, events.NotificationsChanged{UserID: "person"}, cache) {
		t.Fatal("root received strictly personal event")
	}
	if !allowed(context.Background(), cfg, root, events.Notification{UserID: &owner}, cache) {
		t.Fatal("root lost notice override")
	}
}
func TestEventWireRevocationIndeterminateRetriesAndCloses(t *testing.T) {
	a, _, s, h := fixture(t)
	var generation atomic.Uint64
	h.config.RevocationGeneration = generation.Load
	h.timings.revokePoll = 5 * time.Millisecond
	c := dial(t, s)
	a.setError(core.Error{Kind: core.Internal, Detail: "temporary"})
	before := a.calls.Load()
	generation.Add(1)
	deadline := time.Now().Add(time.Second)
	for a.calls.Load() < before+2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if a.calls.Load() < before+2 {
		t.Fatal("indeterminate generation acknowledged")
	}
	a.setError(core.Error{Kind: core.Unauthorized})
	c.SetReadDeadline(time.Now().Add(time.Second))
	_, _, e := c.ReadMessage()
	var ce *ws.CloseError
	if !errors.As(e, &ce) || ce.Code != 4401 || ce.Text != "credential revoked" {
		t.Fatalf("%v", e)
	}
}

func TestBearerHeaderSourceVisibleASCII(t *testing.T) {
	for _, raw := range []string{"otto-bearer, \u00a0valid\u00a0", "otto-bearer, valid\x7f", "otto-bearer, gültig"} {
		headers := http.Header{"Sec-Websocket-Protocol": []string{raw}}
		if _, ok := TokenFromSubprotocol(headers); ok {
			t.Fatalf("accepted non-str HeaderValue %q", raw)
		}
	}
	for _, raw := range []string{"otto-bearer, valid, ignored", "\totto-bearer,\tvalid\t"} {
		headers := http.Header{"Sec-Websocket-Protocol": []string{raw}}
		token, ok := TokenFromSubprotocol(headers)
		if !ok || token != "valid" {
			t.Fatal(token, ok)
		}
	}
}
