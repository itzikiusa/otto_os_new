package databasechangeshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/databasechanges"
	"otto/internal/dbdrivers/model"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type explorer struct{}

func (explorer) PreflightApprovedChange(context.Context, string, string, *string, string) error {
	return nil
}
func (explorer) ChangeTargetFingerprint(context.Context, string, string, *string) (string, error) {
	return "private-fingerprint", nil
}
func (explorer) ExecuteApprovedChange(context.Context, string, string, string) (model.QueryResult, error) {
	return model.EmptyResult(), nil
}

type tokens struct{ a auth.Context }

func (t *tokens) Authenticate(context.Context, string) (auth.Context, error) { return t.a, nil }

type fixture struct {
	h                        *Handler
	s                        *databasechanges.Service
	users                    []identity.User
	a                        auth.Context
	conn                     string
	resolveCalls, guardCalls int
	guardErr                 error
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	p, e := state.Open(ctx, filepath.Join(t.TempDir(), "private.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { p.Close() })
	f := &fixture{}
	for _, name := range []string{"author", "reviewer", "executor"} {
		u, e := identity.New(p).Create(ctx, name, "fixture", name, true)
		if e != nil {
			t.Fatal(e)
		}
		f.users = append(f.users, u)
	}
	f.a = auth.Context{RealUser: f.users[0], EffectiveUser: f.users[0]}
	c, e := connectionsrepo.New(p).Create(ctx, connectionsrepo.NewConnection{Name: "private", Kind: connectionsrepo.Postgres, Params: json.RawMessage(`{}`), CreatedBy: f.users[0].ID})
	if e != nil {
		t.Fatal(e)
	}
	f.conn = c.ID
	f.s, e = databasechanges.New(databasechanges.Options{Store: p, Explorer: explorer{}, Authenticator: &tokens{a: auth.Context{RealUser: f.users[2], EffectiveUser: f.users[2]}}, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { f.s.Close(context.Background()) })
	f.h, e = New(Options{Store: p, Service: f.s, Resolve: func(*http.Request) (auth.Context, error) { f.resolveCalls++; return f.a, nil }, ReadOnlyGuard: func(*http.Request, auth.Context) error { f.guardCalls++; return f.guardErr }})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *fixture) request(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer private-fixture")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func requireStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("got %d want %d: %s", w.Code, want, w.Body.String())
	}
}
func TestMethodsAndAuthenticationPrecedeExtraction(t *testing.T) {
	f := setup(t)
	w := f.request("DELETE", "/api/v1/database-changes", "{")
	requireStatus(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD,POST" || f.resolveCalls != 0 {
		t.Fatal(w.Header(), f.resolveCalls)
	}
	f.a = auth.Context{}
	requireStatus(t, f.request("POST", "/api/v1/database-changes", "{"), 401)
	f.a = auth.Context{RealUser: f.users[0], EffectiveUser: f.users[0], MCPOnly: true}
	w = f.request("POST", "/api/v1/database-changes/id/approve", "{")
	requireStatus(t, w, 403)
	if !strings.Contains(w.Body.String(), "mcp-restricted token") || f.guardCalls != 0 {
		t.Fatal(w.Body.String(), f.guardCalls)
	}
	f.a.MCPOnly = false
	session := "agent"
	f.a.MCPSessionID = &session
	w = f.request("POST", "/api/v1/database-changes/id/approve", "{")
	requireStatus(t, w, 403)
	if !strings.Contains(w.Body.String(), "person signed in") || f.guardCalls != 0 {
		t.Fatal(w.Body.String(), f.guardCalls)
	}
	f.a.MCPSessionID = nil
	f.guardErr = core.Error{Kind: core.Forbidden, Detail: "private read-only guard"}
	w = f.request("POST", "/api/v1/database-changes", "{")
	requireStatus(t, w, 403)
	if !strings.Contains(w.Body.String(), "private read-only guard") {
		t.Fatal(w.Body.String())
	}
}
func TestSourceJSONQueryAndHEADContracts(t *testing.T) {
	f := setup(t)
	for _, body := range []string{`{}`, `{"title":null,"script":"select 1","targets":[]}`, `{"title":"x","script":"select 1","targets":[{"node":"shop"}]}`} {
		w := f.request("POST", "/api/v1/database-changes", body)
		requireStatus(t, w, 422)
	}
	requireStatus(t, f.request("POST", "/api/v1/database-changes", "{"), 400)
	requireStatus(t, f.request("GET", "/api/v1/database-changes?before=x&before=y", ""), 400)
	requireStatus(t, f.request("GET", "/api/v1/database-changes?unknown=x&unknown=y", ""), 200)
	w := f.request("HEAD", "/api/v1/database-changes", "")
	requireStatus(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") != "2" {
		t.Fatal(w.Body.String(), w.Header())
	}
}
func TestAllSourceHTTPActionsUseDurableReviewedWorkflow(t *testing.T) {
	f := setup(t)
	body := `{"title":"Change","script":"ALTER TABLE t ADD x int","targets":[{"connection_id":"` + f.conn + `","node":"shop"}]}`
	w := f.request("POST", "/api/v1/database-changes", body)
	requireStatus(t, w, 200)
	var c databasechanges.Change
	if e := json.Unmarshal(w.Body.Bytes(), &c); e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/database-changes/" + c.ID
	for _, p := range []string{"", "/executors"} {
		requireStatus(t, f.request("GET", base+p, ""), 200)
	}
	w = f.request("PUT", base, `{"revision":1,`+body[1:])
	requireStatus(t, w, 200)
	w = f.request("POST", base+"/validate", `{"revision":2,"executor_id":"`+f.users[2].ID+`"}`)
	requireStatus(t, w, 200)
	requireStatus(t, f.request("POST", base+"/submit", `{"revision":2}`), 200)
	f.a = auth.Context{RealUser: f.users[1], EffectiveUser: f.users[1]}
	requireStatus(t, f.request("POST", base+"/reject", `{"revision":2,"note":"needs changes"}`), 200)
	f.a = auth.Context{RealUser: f.users[0], EffectiveUser: f.users[0]}
	requireStatus(t, f.request("POST", base+"/validate", `{"revision":2,"executor_id":"`+f.users[2].ID+`"}`), 200)
	requireStatus(t, f.request("POST", base+"/submit", `{"revision":2}`), 200)
	f.a = auth.Context{RealUser: f.users[1], EffectiveUser: f.users[1]}
	requireStatus(t, f.request("POST", base+"/approve", `{"revision":2}`), 200)
	f.a = auth.Context{RealUser: f.users[2], EffectiveUser: f.users[2]}
	requireStatus(t, f.request("POST", base+"/execute", `{"revision":1}`), 409)
	requireStatus(t, f.request("POST", base+"/reconcile", `{"revision":2,"attempt_id":"missing","outcome":"succeeded","note":"manually verified"}`), 400)
	f.a = auth.Context{RealUser: f.users[0], EffectiveUser: f.users[0]}
	requireStatus(t, f.request("POST", base+"/cancel", `{"revision":2}`), 200)
	w = f.request("GET", base, "")
	requireStatus(t, w, 200)
	var d databasechanges.Detail
	if e := json.Unmarshal(w.Body.Bytes(), &d); e != nil || d.Change.Status != "cancelled" || len(d.History) < 7 {
		t.Fatal(d, e)
	}
}

func TestHTTPExecuteClaimsOnlyPersistedApprovedArtifact(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	a := func(i int) auth.Context { return auth.Context{RealUser: f.users[i], EffectiveUser: f.users[i]} }
	c, e := f.s.Create(ctx, a(0), databasechanges.Input{Title: "private reviewed", Script: "ALTER TABLE t ADD x int", Targets: []databasechanges.Target{{ConnectionID: f.conn, Node: "db:shop"}}})
	if e != nil {
		t.Fatal(e)
	}
	c, e = f.s.Validate(ctx, a(0), c.ID, c.Revision, f.users[2].ID)
	if e != nil {
		t.Fatal(e)
	}
	c, e = f.s.Submit(ctx, a(0), c.ID, c.Revision, "")
	if e != nil {
		t.Fatal(e)
	}
	c, e = f.s.Review(ctx, a(1), c.ID, c.Revision, "", true)
	if e != nil {
		t.Fatal(e)
	}
	f.a = a(2)
	base := "/api/v1/database-changes/" + c.ID
	w := f.request("POST", base+"/execute", `{"revision":1}`)
	requireStatus(t, w, 200)
	var claimed databasechanges.Change
	if e = json.Unmarshal(w.Body.Bytes(), &claimed); e != nil || claimed.Status != "running" {
		t.Fatal(claimed, e)
	}
	deadline := time.Now().Add(time.Second)
	for {
		d, e := f.s.Detail(ctx, f.a, c.ID)
		if e != nil {
			t.Fatal(e)
		}
		if d.Change.Status == "succeeded" {
			if len(d.Attempts) != 1 || d.Attempts[0].State != "succeeded" {
				t.Fatal(d)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("mock execution did not finalize")
		}
		time.Sleep(time.Millisecond)
	}
	requireStatus(t, f.request("POST", base+"/execute", `{"revision":1}`), 409)
}

func TestHEADSourceExtractionErrorsSuppressBodyAndPreserveLength(t *testing.T) {
	f := setup(t)
	for _, path := range []string{"/api/v1/database-changes?before=x&before=y", "/api/v1/database-changes/%ff"} {
		get := f.request("GET", path, "")
		head := f.request("HEAD", path, "")
		requireStatus(t, get, 400)
		requireStatus(t, head, 400)
		if head.Body.Len() != 0 || head.Header().Get("Content-Length") != get.Header().Get("Content-Length") || head.Header().Get("Content-Length") == "" {
			t.Fatal(path, head.Body.String(), head.Header(), get.Header())
		}
	}
}
