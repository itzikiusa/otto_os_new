package improve

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

type improveHTTPFixture struct {
	e      *Engine
	f      *feedbackFixture
	h      http.Handler
	o      HTTPOptions
	tokens map[string]string
	users  map[string]identity.User
}

func improveHTTPSetup(t *testing.T) *improveHTTPFixture {
	t.Helper()
	e, f := evolveEngine(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		return Proposal{RunSummary: "private learned"}, nil
	}))
	ctx := context.Background()
	out := &improveHTTPFixture{e: e, f: f, tokens: map[string]string{}, users: map[string]identity.User{}}
	for _, name := range []string{"root", "editor", "viewer", "outsider", "denied"} {
		u, x := identity.New(f.s).Create(ctx, name, "private-unused-hash", name, name == "root")
		if x != nil {
			t.Fatal(x)
		}
		out.users[name] = u
		if name == "root" {
			ws, x := workspaces.New(f.s).Create(ctx, "private improvement", f.root, u.ID)
			if x != nil {
				t.Fatal(x)
			}
			f.ws = ws.ID
		}
		if name == "editor" || name == "viewer" {
			if _, x := f.s.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,?)`, f.ws, u.ID, name); x != nil {
				t.Fatal(x)
			}
		}
		if name != "denied" {
			if x := access.NewGrantsRepo(f.s).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.SelfImprovement, Capability: access.Admin}}); x != nil {
				t.Fatal(x)
			}
		}
		token, _, x := auth.New(f.s).IssueAPIToken(ctx, u.ID, nil)
		if x != nil {
			t.Fatal(x)
		}
		out.tokens[name] = token
	}
	out.o = HTTPOptions{Engine: e, Resolve: func(r *http.Request) (auth.Context, error) {
		return auth.New(f.s).Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(*http.Request, auth.Context, string) error { return nil }}
	var x error
	out.h, x = NewHTTP(out.o)
	if x != nil {
		t.Fatal(x)
	}
	return out
}
func (f *improveHTTPFixture) call(method, path, user, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+f.tokens[user])
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func improveStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("got%d want%d %s", w.Code, want, w.Body.String())
	}
}

const configBody = `{"enabled":true,"cadence_minutes":60,"lookback_hours":24,"skill_allowlist":[],"autonomy":"propose"}`

func TestImproveHTTPSourceBindingsAuthAndEveryHeadError(t *testing.T) {
	t.Parallel()
	f := improveHTTPSetup(t)
	if len(HTTPBindings()) != 10 {
		t.Fatal(HTTPBindings())
	}
	for _, b := range HTTPBindings() {
		path := strings.NewReplacer("{id}", f.f.ws, "{run_id}", "none", "{eid}", "none").Replace(b.Pattern)
		improveStatus(t, f.call(b.Method, path, "", ""), 401)
		if b.Method == "GET" {
			w := f.call("HEAD", path, "", "")
			improveStatus(t, w, 401)
			if w.Body.Len() != 0 {
				t.Fatal("HEAD auth body", w.Body.String())
			}
		}
	}
	path := "/api/v1/workspaces/" + f.f.ws + "/self-improvement"
	improveStatus(t, f.call("GET", path, "viewer", ""), 200)
	improveStatus(t, f.call("GET", path, "outsider", ""), 403)
	improveStatus(t, f.call("GET", path, "denied", ""), 403)
	w := f.call("DELETE", path, "", "")
	improveStatus(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD,PUT" {
		t.Fatal(w.Header())
	}
}
func TestImproveHTTPConfigExtractsBeforeHandlerRoleAndReschedules(t *testing.T) {
	t.Parallel()
	f := improveHTTPSetup(t)
	path := "/api/v1/workspaces/" + f.f.ws + "/self-improvement"
	improveStatus(t, f.call("PUT", path, "editor", `{}`), 422)
	improveStatus(t, f.call("PUT", path, "editor", configBody), 403)
	w := f.call("PUT", path, "root", configBody)
	improveStatus(t, w, 200)
	var cfg Config
	if x := json.Unmarshal(w.Body.Bytes(), &cfg); x != nil || len(cfg.Providers) != 1 || cfg.Providers[0] != "claude" || cfg.NextRunAt == nil {
		t.Fatal(cfg, x, w.Body.String())
	}
	for _, body := range []string{`{"enabled":true,"enabled":false}`, `{"enabled":null}`, `{"enabled":true,"cadence_minutes":-1}`, `{"enabled":true,"cadence_minutes":60,"lookback_hours":24,"skill_allowlist":null,"autonomy":"auto"}`} {
		improveStatus(t, f.call("PUT", path, "root", body), 422)
	}
	improveStatus(t, f.call("PUT", path, "root", configBody+" trailing"), 400)
	r := httptest.NewRequest("PUT", path, strings.NewReader(configBody))
	r.Header.Set("Authorization", "Bearer "+f.tokens["root"])
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	improveStatus(t, w, 415)
	improveStatus(t, f.call("PUT", path, "root", `{"unknown":"`+strings.Repeat("x", 2*1024*1024)+`"}`), 413)
}
func TestImproveHTTPQueryExtractionPrecedesRoleAndManualActionsAreBodyless(t *testing.T) {
	t.Parallel()
	f := improveHTTPSetup(t)
	path := "/api/v1/workspaces/" + f.f.ws + "/improvement/edits"
	w := f.call("GET", path+"?status=pending&status=applied", "outsider", "")
	improveStatus(t, w, 400)
	if !strings.Contains(w.Body.String(), "duplicate field `status`") {
		t.Fatal(w.Body.String())
	}
	before := "previous"
	p := f.f.root + "/MEMORY.md"
	writeEvidence(t, p, before)
	id := manualEdit(t, f.f, p, Modify, &before, "next", "pending")
	improveStatus(t, f.call("GET", path+"?status=%FF%GG", "viewer", ""), 200)
	w = f.call("POST", "/api/v1/improvement/edits/"+id+"/reject", "editor", "not JSON ignored")
	improveStatus(t, w, 200)
	row, x := f.e.GetEdit(context.Background(), id)
	if x != nil || row.Status != EditRejected {
		t.Fatal(row, x)
	}
	w = f.call("HEAD", "/api/v1/improvement/runs/missing", "root", "")
	improveStatus(t, w, 404)
	if w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
}
func TestImproveHTTPCredentialGuardPrecedesScopeAndBody(t *testing.T) {
	t.Parallel()
	f := improveHTTPSetup(t)
	resolve := f.o.Resolve
	f.o.Resolve = func(r *http.Request) (auth.Context, error) {
		a, x := resolve(r)
		a.Scope = &auth.SessionScope{SessionID: "private", Role: auth.Editor}
		return a, x
	}
	observed := false
	f.o.Guard = func(r *http.Request, a auth.Context, pattern string) error {
		observed = auth.RequestIsAgent(r.Context())
		return core.Error{Kind: core.Forbidden, Detail: "owned managed read-only guard"}
	}
	var x error
	f.h, x = NewHTTP(f.o)
	if x != nil {
		t.Fatal(x)
	}
	w := f.call("PUT", "/api/v1/workspaces/"+f.f.ws+"/self-improvement", "root", `{`)
	improveStatus(t, w, 403)
	if !observed || !strings.Contains(w.Body.String(), "owned managed read-only guard") {
		t.Fatal(observed, w.Body.String())
	}
}
func TestImproveHTTPQueuedRunBodyIgnoredAndCloseJoins(t *testing.T) {
	t.Parallel()
	f := improveHTTPSetup(t)
	path := "/api/v1/workspaces/" + f.f.ws + "/self-improvement/run"
	w := f.call("POST", path, "editor", "malformed ignored body")
	improveStatus(t, w, 200)
	var response struct {
		RunID string `json:"run_id"`
	}
	if x := json.Unmarshal(w.Body.Bytes(), &response); x != nil || response.RunID == "" {
		t.Fatal(response, x)
	}
	if x := f.e.Close(context.Background()); x != nil {
		t.Fatal(x)
	}
	r, x := f.e.repo.getRun(context.Background(), response.RunID)
	if x != nil || r.Status == "running" {
		t.Fatal(r, x)
	}
}
func TestImproveHTTPEvolveActualStatusGatePreservesSourceArchiveBehavior(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"running", "working", "idle", "exited", "reconnectable"} {
		t.Run(status, func(t *testing.T) {
			f := improveHTTPSetup(t)
			s := evidenceSession(t, f.e, f.f, "agy")
			if _, x := f.f.s.Writer.Exec(`UPDATE sessions SET status=?,archived=1 WHERE id=?`, status, s.ID); x != nil {
				t.Fatal(x)
			}
			w := f.call("POST", "/api/v1/sessions/"+s.ID+"/evolve", "root", "not JSON")
			want := 200
			if status == "exited" || status == "reconnectable" {
				want = 400
			}
			improveStatus(t, w, want)
		})
	}
}
func TestImproveHTTPMCPThenGuardThenScopeThenFeature(t *testing.T) {
	t.Parallel()
	f := improveHTTPSetup(t)
	resolve := f.o.Resolve
	guardCalled := false
	f.o.Resolve = func(r *http.Request) (auth.Context, error) {
		a, x := resolve(r)
		a.MCPOnly = true
		a.Scope = &auth.SessionScope{SessionID: "private", OTPPending: true}
		return a, x
	}
	f.o.Guard = func(*http.Request, auth.Context, string) error {
		guardCalled = true
		return core.Error{Kind: core.Forbidden, Detail: "guard must lose to mcp"}
	}
	var x error
	f.h, x = NewHTTP(f.o)
	if x != nil {
		t.Fatal(x)
	}
	path := "/api/v1/workspaces/" + f.f.ws + "/self-improvement"
	w := f.call("GET", path, "denied", "")
	improveStatus(t, w, 403)
	if guardCalled || !strings.Contains(w.Body.String(), "mcp-restricted token") {
		t.Fatal(guardCalled, w.Body.String())
	}
	f.o.Resolve = func(r *http.Request) (auth.Context, error) {
		a, x := resolve(r)
		a.Scope = &auth.SessionScope{SessionID: "private", OTPPending: true}
		return a, x
	}
	f.o.Guard = func(*http.Request, auth.Context, string) error { return nil }
	f.h, x = NewHTTP(f.o)
	if x != nil {
		t.Fatal(x)
	}
	w = f.call("GET", path, "denied", "")
	improveStatus(t, w, 403)
	if !strings.Contains(w.Body.String(), "share requires email-OTP verification") {
		t.Fatal(w.Body.String())
	}
}
