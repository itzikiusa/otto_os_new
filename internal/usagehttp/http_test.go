package usagehttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, root bool, guard RequestGuard) (http.Handler, *state.Store, *usage.Engine) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	if e = s.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('owner','owner','fixture','Owner',0,'2026-01-01T00:00:00Z'); INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w','Workspace','/private-fixture','2026-01-01T00:00:00Z')`)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	repo := sessionsrepo.New(s)
	bus, _ := events.NewBus(64)
	manager := sessionmanager.New(repo, bus, nil, sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir(), Isolated: true})
	cfg := usage.DefaultConfig()
	cfg.Enabled = false
	engine := usage.StartEngine(ctx, cfg, t.TempDir(), usage.EngineOptions{Locate: func(*string) (string, error) { return "", nil }})
	t.Cleanup(func() { engine.Close() })
	b, e := budget.New(s, engine)
	if e != nil {
		t.Fatal(e)
	}
	if guard == nil {
		guard = func(*http.Request, auth.Context, string) error { return nil }
	}
	user := identity.User{ID: "owner", IsRoot: root}
	h, e := New(Options{Engine: engine, Settings: settings.New(s), Sessions: repo, Workspaces: workspaces.New(s), Manager: manager, Budgets: b, Resolve: func(*http.Request) (auth.Context, error) {
		return auth.Context{RealUser: user, EffectiveUser: user}, nil
	}, Policy: NewPolicy(s, guard)})
	if e != nil {
		t.Fatal(e)
	}
	return h, s, engine
}
func request(h http.Handler, method, path, body, media string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestSourceBindingsAndUnavailableBodies(t *testing.T) {
	h, _, _ := fixture(t, true, nil)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{{"GET", "/usage/status", "", 200}, {"GET", "/usage/summary", "", 200}, {"GET", "/usage/by-kind", "", 200}, {"GET", "/usage/report", "", 200}, {"GET", "/usage/metrics", "", 200}, {"GET", "/usage/attribution", "", 200}, {"GET", "/usage/budgets", "", 200}, {"PUT", "/usage/budgets", "{}", 200}, {"PUT", "/usage/config", `{"enabled":false}`, 200}, {"POST", "/usage/forecast", `{"feature":"review","provider":"claude"}`, 200}, {"POST", "/ingest/usage", "{}", 204}, {"GET", "/sessions/missing/usage", "", 404}, {"GET", "/workspaces/w/sessions/usage?days=9999", "", 200}} {
		w := request(h, tc.method, tc.path, tc.body, "application/json")
		if w.Code != tc.status {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	w := request(h, "GET", "/workspaces/w/sessions/usage?days=9999", "", "")
	if w.Body.String() != `{"available":false,"days":365,"sessions":[]}` {
		t.Fatal(w.Body.String())
	}
	for _, path := range []string{"/usage/install", "/usage/ccusage-check", "/usage/config"} {
		w := request(h, "DELETE", path, "", "")
		if w.Code != 405 {
			t.Errorf("%s %d", path, w.Code)
		}
	}
	if w := request(h, "HEAD", "/usage/status", "", ""); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceGuardExtractionRootAndIngestOrder(t *testing.T) {
	h, _, _ := fixture(t, false, func(*http.Request, auth.Context, string) error {
		return core.Error{Kind: core.Forbidden, Detail: "host denied"}
	})
	w := request(h, "POST", "/usage/forecast", "{", "application/json")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "host denied") {
		t.Fatal(w.Code, w.Body.String())
	}
	// Ingest is exempt but JSON extraction still precedes credential verification.
	for _, tc := range []struct {
		body, media string
		code        int
	}{{"{}", "", 415}, {"{", "application/json", 400}, {`{"input_tokens":-1}`, "application/json", 422}, {"{}", "application/json", 204}} {
		w := request(h, "POST", "/ingest/usage", tc.body, tc.media)
		if w.Code != tc.code {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	root, _, _ := fixture(t, true, nil)
	for _, tc := range []struct {
		path, body string
		code       int
	}{{"/usage/forecast", `{"feature":false}`, 422}, {"/usage/forecast", `{"feature":"x","provider":"x"}`, 200}, {"/usage/config", `{"retention_days":4294967296}`, 422}, {"/usage/config", `[]`, 422}} {
		method := "POST"
		if tc.path == "/usage/config" {
			method = "PUT"
		}
		w := request(root, method, tc.path, tc.body, "application/json")
		if w.Code != tc.code {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
}
func TestSourceConfigClampsPersistenceAndStatusPrivacy(t *testing.T) {
	h, s, _ := fixture(t, true, nil)
	w := request(h, "PUT", "/usage/config", `{"enabled":false,"retention_days":0,"metrics_interval_secs":18446744073709551615,"clickhouse_path":"  /fixture/bin  "}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	raw, e := settings.New(s).Get(context.Background(), "usage")
	if e != nil {
		t.Fatal(e)
	}
	c := usage.ConfigFromJSON(raw)
	if c.RetentionDays != 1 || c.MetricsIntervalSecs != 3600 || c.ClickHousePath == nil || *c.ClickHousePath != "  /fixture/bin  " {
		t.Fatal(c)
	}
	// Source direct identity controls privacy; feature permission is a separate axis.
	nonroot, _, _ := fixture(t, false, nil)
	w = request(nonroot, "GET", "/usage/status", "", "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	var value map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &value)
}

// Original routes/usage.rs assertions, kept with their exact source vectors.
func TestOriginalFilterKeepsOnlyVisibleSessions(t *testing.T) {
	rows := []usage.SessionTotals{{SessionID: "a", TotalTokens: 10, CostUSD: .5}, {SessionID: "b", TotalTokens: 20, CostUSD: .5}, {SessionID: "c", TotalTokens: 30, CostUSD: .5}}
	got := filterTotals(rows, map[string]bool{"a": true, "c": true, "zzz": true})
	if len(got) != 2 || got[0].SessionID != "a" || got[1].SessionID != "c" {
		t.Fatal(got)
	}
}
func TestOriginalRootSeesEverythingOthersOnlyTheirSessions(t *testing.T) {
	rows := []sessionsrepo.UsageLabelRow{{ID: "s1", CreatedBy: "alice"}, {ID: "s2", CreatedBy: "bob"}, {ID: "s3", CreatedBy: "alice"}}
	if got := ownIDs(true, "alice", rows); got != nil {
		t.Fatal(got)
	}
	if got := ownIDs(false, "alice", rows); len(got) != 2 || got[0] != "s1" || got[1] != "s3" {
		t.Fatal(got)
	}
	if got := ownIDs(false, "carol", rows); got == nil || len(got) != 0 {
		t.Fatal(got)
	}
}
func TestSourceResponseStringsAndFloatBits(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	write(w, r, 200, usage.ForecastResp{ProjectedCostUSD: 1000000000000000.1, Basis: "<>&\u2028\u2029\\u003c"})
	want := "{\"projected_cost_usd\":1000000000000000.1,\"basis\":\"<>&\u2028\u2029\\\\u003c\"}"
	if w.Body.String() != want {
		t.Fatalf("got %q want %q", w.Body.String(), want)
	}
}
func TestSourceQueryDuplicatesAndBounds(t *testing.T) {
	h, _, _ := fixture(t, true, nil)
	for _, tc := range []struct{ query, want string }{{"days=1&days=2", "duplicate field `days`"}, {"days=-1", "invalid digit found in string"}, {"days=4294967296", "number too large to fit in target type"}, {"days=", "cannot parse integer from empty string"}, {"otto_only=1", "provided string was not `true` or `false`"}} {
		w := request(h, "GET", "/usage/summary?"+tc.query, "", "")
		if w.Code != 400 || w.Body.String() != "Failed to deserialize query string: "+tc.want {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	w := request(h, "GET", "/usage/summary?days=%2B0&unknown=1&unknown=2", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"days":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSourceIdentityAuthorityAndRootReadPrivacy(t *testing.T) {
	h, s, _ := fixture(t, true, nil)
	handler := h.(*handler)
	user := identity.User{ID: "owner", IsRoot: true}
	sid := "managed-private"
	handler.o.Resolve = func(*http.Request) (auth.Context, error) {
		return auth.Context{RealUser: user, EffectiveUser: user, ManagedSessionID: &sid}, nil
	}
	w := request(h, "PUT", "/usage/config", `{"enabled":false}`, "application/json")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "agent session's credential") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "PUT", "/usage/config", "{", "application/json")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "GET", "/usage/status", "", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), `"data_dir":""`) {
		t.Fatal(w.Code, w.Body.String())
	}
	// Feature/role gates use identity. A granted non-root reads redacted health,
	// while explicit metrics authority still refuses them after query extraction.
	if e := access.NewGrantsRepo(s).SetGrants(context.Background(), "owner", []access.Grant{{Feature: access.Usage, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	user.IsRoot = false
	handler.o.Resolve = func(*http.Request) (auth.Context, error) {
		return auth.Context{RealUser: user, EffectiveUser: user}, nil
	}
	w = request(h, "GET", "/usage/status", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"data_dir":""`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "GET", "/usage/metrics?minutes=no", "", "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "GET", "/usage/metrics", "", "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "GET", "/usage/summary?otto_only=false", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"scope":"own"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceIngestFloatVisitorBits(t *testing.T) {
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"cost_usd":1000000000000000.1}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	m, ok := httpjson.Decode(w, r, ingestSchema)
	if !ok {
		t.Fatal(w.Body.String())
	}
	if n := number[float64](m, "cost_usd"); n != 1000000000000000.0 {
		t.Fatalf("got %.17g source oracle float-12 wants 1000000000000000.0", n)
	}
}
func TestSourceOptionalCrosscheckAndStrictBudgetRead(t *testing.T) {
	h, s, _ := fixture(t, true, nil)
	for _, tc := range []struct {
		body, media string
		code        int
	}{{"not json", "text/plain", 200}, {"{", "application/json", 400}, {`{"days":null}`, "application/json", 200}, {`[null]`, "application/json", 200}, {`[]`, "application/json", 422}} {
		w := request(h, "POST", "/usage/ccusage-check", tc.body, tc.media)
		if w.Code != tc.code {
			t.Fatal(tc, w.Code, w.Body.String())
		}
		if tc.code == 200 && !strings.Contains(w.Body.String(), `"ran":false`) {
			t.Fatal(w.Body.String())
		}
	}
	if e := settings.New(s).Put(context.Background(), budget.SettingsKey, json.RawMessage(`{"enforce":"bad"}`)); e != nil {
		t.Fatal(e)
	}
	w := request(h, "GET", "/usage/budgets", "", "")
	if w.Code != 500 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceHeadErrorHasLengthWithoutBody(t *testing.T) {
	h, _, _ := fixture(t, true, nil)
	w := request(h, "HEAD", "/usage/metrics?minutes=invalid", "", "")
	if w.Code != 400 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
}
func TestSourceCapturedPathDecodeOrderAndHEAD(t *testing.T) {
	h, s, _ := fixture(t, true, nil)
	for _, tc := range []struct{ path, name string }{{"/sessions/%FF/usage", "id"}, {"/workspaces/%FF/sessions/usage?days=invalid", "wid"}} {
		for _, method := range []string{"GET", "HEAD"} {
			w := request(h, method, tc.path, "", "")
			want := "Invalid URL: Invalid UTF-8 in `" + tc.name + "`"
			if w.Code != 400 || method == "GET" && w.Body.String() != want || method == "HEAD" && w.Body.Len() != 0 {
				t.Fatal(tc, method, w.Code, w.Body.String())
			}
		}
	}
	denied, _, _ := fixture(t, true, func(*http.Request, auth.Context, string) error {
		return core.Error{Kind: core.Forbidden, Detail: "host denied"}
	})
	if w := request(denied, "GET", "/sessions/%FF/usage", "", ""); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	hh := h.(*handler)
	session, e := hh.o.Sessions.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "w", CreatedBy: "owner", Kind: sessionmodel.Agent, Provider: "claude", CWD: t.TempDir(), Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec("UPDATE sessions SET id=? WHERE id=?", "private/session", session.ID); e != nil {
		t.Fatal(e)
	}
	w := request(h, "GET", "/sessions/private%2Fsession/usage", "", "")
	if w.Code != 200 || w.Body.String() != "null" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "GET", "/workspaces/private%2Fworkspace/sessions/usage", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"available":false`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
