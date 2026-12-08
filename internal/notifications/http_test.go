package notifications

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/state"
	"strings"
	"testing"
)

type notificationHTTPFixture struct {
	repo             *Repo
	store            *state.Store
	bus              *events.Bus
	service          *Service
	tokens           *auth.Repo
	h                http.Handler
	root, bob, other identity.User
	rt, bt, ot       string
}

func newHTTPFixture(t *testing.T) *notificationHTTPFixture {
	t.Helper()
	repo, s := fixture(t)
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	svc, e := NewService(repo, bus)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	users := identity.New(s)
	root, e := users.Create(ctx, "root", "private-hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	bob, e := users.Create(ctx, "bob", "private-hash", "Bob", false)
	if e != nil {
		t.Fatal(e)
	}
	other, e := users.Create(ctx, "other", "private-hash", "Other", false)
	if e != nil {
		t.Fatal(e)
	}
	if e := s.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w','private','/private-fixture',?)", chronotime.Now().RFC3339())
		return e
	}); e != nil {
		t.Fatal(e)
	}
	tokens := auth.New(s)
	rt, e := tokens.Issue(ctx, root.ID)
	if e != nil {
		t.Fatal(e)
	}
	bt, e := tokens.Issue(ctx, bob.ID)
	if e != nil {
		t.Fatal(e)
	}
	ot, e := tokens.Issue(ctx, other.ID)
	if e != nil {
		t.Fatal(e)
	}
	resolve := func(r *http.Request) (auth.Context, error) {
		value := r.Header.Get("Authorization")
		if !strings.HasPrefix(value, "Bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(r.Context(), strings.TrimPrefix(value, "Bearer "))
	}
	h, e := NewHTTP(HTTPOptions{Service: svc, Resolve: resolve, Policy: NewHTTPPolicy(s)})
	if e != nil {
		t.Fatal(e)
	}
	return &notificationHTTPFixture{repo, s, bus, svc, tokens, h, root, bob, other, rt, bt, ot}
}
func (f *notificationHTTPFixture) request(method, path, token, body, media string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func status(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("HTTP%d want%d: %s", w.Code, want, w.Body.String())
	}
}
func changedEvent(t *testing.T, s *events.Subscription, user string) {
	t.Helper()
	e, err := s.TryRecv()
	v, ok := e.(events.NotificationsChanged)
	if err != nil || !ok || v.UserID != user {
		t.Fatal(e, err)
	}
}
func noEvent(t *testing.T, s *events.Subscription) {
	t.Helper()
	if _, e := s.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal(e)
	}
}
func TestSourceNotificationSettingsWriteIsRootOnly(t *testing.T) {
	f := newHTTPFixture(t)
	server := httptest.NewServer(f.h)
	defer server.Close()
	get, _ := http.NewRequest("GET", server.URL+"/api/v1/notifications/settings", nil)
	get.Header.Set("Authorization", "Bearer "+f.bt)
	res, e := server.Client().Do(get)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := io.ReadAll(res.Body)
	res.Body.Close()
	if e != nil || res.StatusCode != 200 {
		t.Fatal(string(raw), e)
	}
	for _, tc := range []struct {
		token string
		want  int
	}{{f.bt, 403}, {f.rt, 200}} {
		req, _ := http.NewRequest("PUT", server.URL+"/api/v1/notifications/settings", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("Content-Type", "application/json")
		res, e := server.Client().Do(req)
		if e != nil {
			t.Fatal(e)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatal(res.StatusCode, tc.want)
		}
	}
}
func TestHTTPNoticesVisibilityAndMutationEventQuirks(t *testing.T) {
	f := newHTTPFixture(t)
	ctx := context.Background()
	g := mustCreate(t, f.repo, input("global", nil, nil))
	own := mustCreate(t, f.repo, input("own", nil, &f.bob.ID))
	foreign := mustCreate(t, f.repo, input("foreign", nil, &f.other.ID))
	sub := f.bus.Subscribe()
	defer sub.Close()
	w := f.request("GET", "/api/v1/notifications?limit=bad&unknown=%ff", f.bt, "", "")
	status(t, w, 200)
	var got []Notice
	if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil || len(got) != 2 {
		t.Fatal(got, e)
	}
	if strings.Contains(w.Body.String(), "user_id") {
		t.Fatal("owner leaked")
	}
	w = f.request("GET", "/api/v1/notifications", f.rt, "", "")
	status(t, w, 200)
	if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil || len(got) != 3 {
		t.Fatal(got, e)
	}
	status(t, f.request("POST", "/api/v1/notifications/"+g.ID+"/read", f.bt, "garbage", "text/plain"), 204)
	if mustGet(t, f.repo, g.ID).Read {
		t.Fatal("global changed")
	}
	changedEvent(t, sub, f.bob.ID)
	status(t, f.request("DELETE", "/api/v1/notifications/"+foreign.ID, f.bt, "", ""), 204)
	mustGet(t, f.repo, foreign.ID)
	changedEvent(t, sub, f.bob.ID)
	w = f.request("POST", "/api/v1/notifications/read", f.bt, fmt.Sprintf(`{"ids":[%q,%q,%q,"unknown"]}`, g.ID, own.ID, foreign.ID), "application/json")
	status(t, w, 200)
	if w.Body.String() != `{"changed":1}` {
		t.Fatal(w.Body.String())
	}
	changedEvent(t, sub, f.bob.ID)
	noEvent(t, sub)
	status(t, f.request("POST", "/api/v1/notifications/read", f.bt, fmt.Sprintf(`{"ids":[%q]}`, own.ID), "application/json"), 200)
	noEvent(t, sub)
	w = f.request("POST", "/api/v1/notifications/dismiss", f.bt, fmt.Sprintf(`{"ids":[%q,%q,%q]}`, g.ID, own.ID, foreign.ID), "application/json")
	status(t, w, 200)
	if w.Body.String() != `{"changed":1}` {
		t.Fatal(w.Body.String())
	}
	changedEvent(t, sub, f.bob.ID)
	status(t, f.request("POST", "/api/v1/notifications/read-all", f.bt, "ignored", ""), 204)
	changedEvent(t, sub, f.bob.ID)
	status(t, f.request("DELETE", "/api/v1/notifications", f.bt, "", ""), 204)
	changedEvent(t, sub, f.bob.ID)
	mustGet(t, f.repo, g.ID)
	mustGet(t, f.repo, foreign.ID)
	status(t, f.request("DELETE", "/api/v1/notifications", f.rt, "", ""), 204)
	changedEvent(t, sub, f.root.ID)
	all, e := f.repo.List(ctx, -1, Access{})
	if e != nil || len(all) != 0 {
		t.Fatal(all, e)
	}
}
func TestHTTPExtractionOrderBoundsMethodsHEADAndPaths(t *testing.T) {
	f := newHTTPFixture(t)
	valid := `{"expiry_threshold_days":0,"native_enabled":false,"session_events":true}`
	for _, tc := range []struct {
		method, path, token, body, media string
		want                             int
	}{{"PUT", "/api/v1/notifications/settings", f.bt, "{}", "application/json", 422}, {"PUT", "/api/v1/notifications/settings", f.bt, valid, "application/json", 403}, {"PUT", "/api/v1/notifications/settings", f.bt, "{}", "text/plain", 415}, {"PUT", "/api/v1/notifications/settings", "", "{}", "application/json", 401}, {"GET", "/api/v1/notifications", "", "", "", 401}, {"POST", "/api/v1/notifications", f.rt, "{}", "application/json", 405}, {"GET", "/api/v1/notifications/unread", f.rt, "", "", 405}, {"GET", "/api/v1/notifications/missing/read", f.rt, "", "", 405}, {"GET", "/api/v1/notifications/a/unknown", f.rt, "", "", 404}, {"HEAD", "/api/v1/notifications/settings", f.bt, "", "", 200}, {"HEAD", "/api/v1/notifications", f.bt, "", "", 200}, {"HEAD", "/api/v1/notifications/a", f.rt, "", "", 405}, {"DELETE", "/api/v1/notifications/%ff", f.rt, "", "", 400}, {"DELETE", "/api/v1/notifications/%00", f.rt, "", "", 204}} {
		t.Run(tc.method+tc.path+fmt.Sprint(tc.want), func(t *testing.T) {
			w := f.request(tc.method, tc.path, tc.token, tc.body, tc.media)
			status(t, w, tc.want)
			if tc.method == "HEAD" && w.Body.Len() != 0 {
				t.Fatal("HEAD body", w.Body.String())
			}
		})
	}
	for _, tc := range []struct {
		body string
		want int
	}{{`{"ids":[]}`, 200}, {`{"ids":null}`, 422}, {`{"ids":[1]}`, 422}, {`{"ids":[],"ids":[]}`, 422}, {`{}`, 422}, {`{`, 400}, {`[["unknown"]]`, 200}} {
		status(t, f.request("POST", "/api/v1/notifications/read", f.bt, tc.body, "application/json"), tc.want)
	}
	ids := make([]string, 500)
	raw, _ := json.Marshal(struct {
		IDs []string `json:"ids"`
	}{ids})
	status(t, f.request("POST", "/api/v1/notifications/read", f.bt, string(raw), "application/json"), 200)
	ids = append(ids, "")
	raw, _ = json.Marshal(struct {
		IDs []string `json:"ids"`
	}{ids})
	w := f.request("POST", "/api/v1/notifications/read", f.bt, string(raw), "application/json")
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "at most 500 ids per call") {
		t.Fatal(w.Body.String())
	}
	status(t, f.request("POST", "/api/v1/notifications/read", f.bt, strings.Repeat(" ", 2*1024*1024+1), "application/json"), 413)
	status(t, f.request("PUT", "/api/v1/notifications/settings", f.rt, valid, "application/json"), 200)
	v, e := f.repo.GetSettings(context.Background())
	if e != nil || !v.NativeOnWaiting {
		t.Fatal(v, e)
	}
	for _, path := range []string{"/api/v1/notifications", "/api/v1/notifications/settings", "/api/v1/notifications/x", "/api/v1/notifications/x/read"} {
		if !HandlesHTTP(path) {
			t.Fatal(path)
		}
	}
	for _, path := range []string{"/api/v1/notifications/", "/api/v1/notifications/x/read/", "/api/v1/notifications/x/other", "/api/v1/notification", "/api/v1/notificationsx"} {
		if HandlesHTTP(path) {
			t.Fatal(path)
		}
	}
}
func TestHTTPListFixed200AndEncodedNULID(t *testing.T) {
	f := newHTTPFixture(t)
	ctx := context.Background()
	now := chronotime.Now().RFC3339()
	if e := f.store.WithWrite(ctx, func(tx *sql.Tx) error {
		for i := 0; i < 201; i++ {
			_, e := tx.Exec("INSERT INTO notifications(id,created_at,kind,severity,title,body,user_id) VALUES(?,?,'system','info','x','b',?)", fmt.Sprintf("n%03d", i), now, f.bob.ID)
			if e != nil {
				return e
			}
		}
		_, e := tx.Exec("INSERT INTO notifications(id,created_at,kind,severity,title,body,user_id) VALUES(?,?,'system','info','nul','b',?)", "\x00", now, f.bob.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	w := f.request("GET", "/api/v1/notifications?limit=100000", f.bt, "", "")
	status(t, w, 200)
	var rows []Notice
	if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 200 || rows[0].ID != "n200" {
		t.Fatal(len(rows), e)
	}
	status(t, f.request("DELETE", "/api/v1/notifications/%00", f.bt, "", ""), 204)
	if _, e := f.repo.Get(ctx, "\x00"); e == nil {
		t.Fatal("NUL ID not decoded exactly")
	}
}
func TestHTTPCredentialPolicyActualSessionsFailClosed(t *testing.T) {
	f := newHTTPFixture(t)
	ctx := context.Background()
	now := chronotime.Now().RFC3339()
	for _, pair := range []struct{ id, meta string }{{"agent", `{"read_only":false}`}, {"ro", `{"read_only":true}`}} {
		if e := f.store.WithWrite(ctx, func(tx *sql.Tx) error {
			_, e := tx.Exec("INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES(?,'w','agent','shell','x','idle','/tmp',?,?,?,?)", pair.id, f.root.ID, now, now, pair.meta)
			return e
		}); e != nil {
			t.Fatal(e)
		}
	}
	managed, _, e := f.tokens.IssueSessionAPIToken(ctx, f.root.ID, "agent")
	if e != nil {
		t.Fatal(e)
	}
	ro, _, e := f.tokens.IssueSessionAPIToken(ctx, f.root.ID, "ro")
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := f.tokens.IssueMCPToken(ctx, f.root.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := f.tokens.IssueShareToken(ctx, f.root.ID, "agent", auth.Editor, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		method, path, token string
		want                int
	}{{"GET", "/api/v1/notifications", managed, 200}, {"POST", "/api/v1/notifications/read-all", managed, 204}, {"PUT", "/api/v1/notifications/settings", managed, 403}, {"POST", "/api/v1/notifications/read-all", ro, 403}, {"GET", "/api/v1/notifications", ro, 200}, {"GET", "/api/v1/notifications", mcp, 403}, {"GET", "/api/v1/notifications", share, 403}} {
		status(t, f.request(tc.method, tc.path, tc.token, "{}", "application/json"), tc.want)
	}
	w := f.request("PUT", "/api/v1/notifications/settings", managed, "not json", "text/plain")
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "cannot administer Otto") {
		t.Fatal(w.Body.String())
	}
	p := NewHTTPPolicy(f.store)
	a, e := f.tokens.Authenticate(ctx, managed)
	if e != nil {
		t.Fatal(e)
	}
	a.ManagedSessionID = ptr("missing")
	r := httptest.NewRequest("POST", "/api/v1/notifications/read-all", nil)
	if e := p.Authorize(r, a, "/api/v1/notifications/read-all"); e == nil {
		t.Fatal("missing binding allowed")
	}
	a.Scope = &auth.SessionScope{OTPPending: true}
	a.ManagedSessionID = nil
	r = httptest.NewRequest("GET", "/api/v1/notifications", nil)
	if e := p.Authorize(r, a, "/api/v1/notifications"); e == nil || !strings.Contains(e.Error(), "email-OTP") {
		t.Fatal(e)
	}
}

type nilHTTPPolicy struct{}

func (*nilHTTPPolicy) Authorize(*http.Request, auth.Context, string) error {
	panic("typed nil should never be called")
}
func TestHTTPRequiresConcreteDependencies(t *testing.T) {
	f := newHTTPFixture(t)
	resolve := func(*http.Request) (auth.Context, error) { return auth.Context{}, core.Error{Kind: core.Unauthorized} }
	var p *nilHTTPPolicy
	for _, o := range []HTTPOptions{{}, {Service: f.service, Resolve: resolve}, {Service: f.service, Resolve: resolve, Policy: p}, {Service: &Service{}, Resolve: resolve, Policy: NewHTTPPolicy(f.store)}} {
		if _, e := NewHTTP(o); e == nil {
			t.Fatal("incomplete constructor accepted")
		}
	}
}

func TestHTTPHEADFailuresSettingsSilenceAndSourceCredentialOrdering(t *testing.T) {
	f := newHTTPFixture(t)
	sub := f.bus.Subscribe()
	defer sub.Close()
	get := f.request("GET", "/api/v1/notifications/settings", "", "", "")
	head := f.request("HEAD", "/api/v1/notifications/settings", "", "", "")
	status(t, head, 401)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != get.Header().Get("Content-Length") {
		t.Fatal(head.Body.String(), head.Header(), get.Header())
	}
	status(t, f.request("POST", "/api/v1/notifications", "", "{}", "application/json"), 405)
	status(t, f.request("PUT", "/api/v1/notifications/settings", f.rt, `{"expiry_threshold_days":3,"native_enabled":true,"session_events":true}`, "application/json"), 200)
	noEvent(t, sub)
	for _, bad := range []string{`{"ids":[] ,"ids":[]}`, `{"ids":[null]}`, `{"ids":["x","x"],"unknown":"\ud800"}`} {
		w := f.request("POST", "/api/v1/notifications/dismiss", f.bt, bad, "application/json")
		if strings.Contains(bad, "unknown") {
			status(t, w, 200)
		} else {
			status(t, w, 422)
		}
		noEvent(t, sub)
	}
	if e := f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE notification_settings SET settings_json='{}'")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	head = f.request("HEAD", "/api/v1/notifications/settings", f.bt, "", "")
	status(t, head, 500)
	if head.Body.Len() != 0 {
		t.Fatal(head.Body.String())
	}
	p := NewHTTPPolicy(f.store)
	a, e := f.tokens.Authenticate(context.Background(), f.rt)
	if e != nil {
		t.Fatal(e)
	}
	a.Scope = &auth.SessionScope{OTPPending: true}
	r := httptest.NewRequest("PUT", "/api/v1/notifications/settings", nil)
	e = p.Authorize(r, a, "/api/v1/notifications/settings")
	if e == nil || !strings.Contains(e.Error(), "cannot administer Otto") {
		t.Fatal("Admin must precede share", e)
	}
	a.MCPOnly = true
	e = p.Authorize(r, a, "/api/v1/notifications/settings")
	if e == nil || !strings.Contains(e.Error(), "mcp-restricted token") {
		t.Fatal("MCP-only must precede Admin", e)
	}
}
func TestHTTPManagedRootRetainsSourceNoticeAccessAndCorruptBindingFailsClosed(t *testing.T) {
	f := newHTTPFixture(t)
	ctx := context.Background()
	now := chronotime.Now().RFC3339()
	if e := f.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES('bound','w','agent','shell','x','idle','/tmp',?,?,?,'{}')", f.root.ID, now, now)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	token, _, e := f.tokens.IssueSessionAPIToken(ctx, f.root.ID, "bound")
	if e != nil {
		t.Fatal(e)
	}
	global := mustCreate(t, f.repo, input("global", nil, nil))
	status(t, f.request("POST", "/api/v1/notifications/read-all", token, "", ""), 204)
	if !mustGet(t, f.repo, global.ID).Read {
		t.Fatal("withheld root authority must not erase IsRoot for notice scope")
	}
	for _, raw := range []string{`{"unused":"\ud800"}`, `{"unused":1e400}`, `{"read_only":true}`} {
		if e := f.store.WithWrite(ctx, func(tx *sql.Tx) error {
			_, e := tx.Exec("UPDATE sessions SET meta_json=? WHERE id='bound'", raw)
			return e
		}); e != nil {
			t.Fatal(e)
		}
		w := f.request("POST", "/api/v1/notifications/read-all", token, "", "")
		status(t, w, 403)
		if !strings.Contains(w.Body.String(), "read-only") {
			t.Fatal(w.Body.String())
		}
	}
	if e := f.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE sessions SET meta_json='{}',created_at='bad' WHERE id='bound'")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	status(t, f.request("POST", "/api/v1/notifications/read-all", token, "", ""), 403)
}
