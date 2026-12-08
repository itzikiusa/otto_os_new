package vaultdocs

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/workspaces"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

var httpSourceBindings = []HTTPBinding{
	{"POST", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/run"},
	{"POST", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/refine"},
	{"GET", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/refine-session"},
	{"DELETE", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/refine-session"},
	{"GET", "/api/v1/workspaces/{ws}/vault/vaults/{id}/docs-agents/runs"},
	{"GET", "/api/v1/vault/docs-agents/runs/{run_id}"},
	{"DELETE", "/api/v1/vault/docs-agents/runs/{run_id}"},
	{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/cancel"},
	{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/resolve"},
	{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/agents/{index}/retry"},
	{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/summarizer/retry"},
	{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/review/rounds/{iteration}/reviewers/{index}/retry"},
	{"POST", "/api/v1/vault/docs-agents/runs/{run_id}/review/rounds/{iteration}/revision/retry"},
}

type docsHTTPFixture struct {
	*liveRuntimeFixture
	h          http.Handler
	tokens     map[string]string
	guardCalls int
}

func newDocsHTTPFixture(t *testing.T) *docsHTTPFixture {
	t.Helper()
	f := &docsHTTPFixture{liveRuntimeFixture: newLiveRuntimeFixture(t), tokens: map[string]string{}}
	ctx := context.Background()
	repo := auth.New(f.s.store)
	grants := access.NewGrantsRepo(f.s.store)
	users := map[string]identity.User{"owner": f.user}
	for _, name := range []string{"denied", "viewer", "outsider", "role-viewer"} {
		u, e := identity.New(f.s.store).Create(ctx, "http-"+name, "private hash", name, false)
		if e != nil {
			t.Fatal(e)
		}
		users[name] = u
		if name != "outsider" {
			role := workspaces.Editor
			if name == "viewer" || name == "role-viewer" {
				role = workspaces.Viewer
			}
			if e = workspaces.New(f.s.store).SetMember(ctx, f.workspace.ID, u.ID, role); e != nil {
				t.Fatal(e)
			}
		}
	}
	for name, u := range users {
		cap := access.Edit
		if name == "viewer" {
			cap = access.View
		}
		if name != "denied" {
			if e := grants.SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Product, Capability: cap}}); e != nil {
				t.Fatal(e)
			}
		}
		token, _, e := repo.IssueAPIToken(ctx, u.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		f.tokens[name] = token
	}
	token, e := repo.IssueMCPToken(ctx, f.user.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.tokens["mcp"] = token
	token, _, e = repo.IssueShareToken(ctx, f.user.ID, "private-unstarted-session", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.tokens["share"] = token
	token, _, _, e = repo.IssueShareOTPToken(ctx, f.user.ID, "private-unstarted-session", auth.Viewer, 3600, nil, "private@example.invalid")
	if e != nil {
		t.Fatal(e)
	}
	f.tokens["otp"] = token
	e = f.s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES('private-managed',?,'agent','fixture','private','exited',?,?,'now','now','{}')`, f.workspace.ID, f.vault.RootPath, f.user.ID)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	token, _, e = repo.IssueSessionAPIToken(ctx, f.user.ID, "private-managed")
	if e != nil {
		t.Fatal(e)
	}
	f.tokens["managed"] = token
	f.h, e = NewHTTP(NewHTTPOptions{Service: f.s, Resolve: func(r *http.Request) (auth.Context, error) {
		return repo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(r *http.Request, a auth.Context, pattern string) error {
		f.guardCalls++
		if r.Header.Get("X-Private-Guard-Deny") == "1" {
			return core.Error{Kind: core.Forbidden, Detail: "private host guard denied"}
		}
		if a.ManagedSessionID != nil && r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS" {
			if !auth.RequestIsAgent(r.Context()) || !auth.RequestCredentialFrom(r.Context()).RootWithheld {
				return core.Error{Kind: core.Internal, Detail: "credential attribution missing"}
			}
			return core.Error{Kind: core.Forbidden, Detail: "private managed credential is read-only"}
		}
		return nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *docsHTTPFixture) path(pattern, id string) string {
	p := strings.ReplaceAll(pattern, "{ws}", f.workspace.ID)
	p = strings.ReplaceAll(p, "{id}", strconv.FormatInt(f.vault.ID, 10))
	p = strings.ReplaceAll(p, "{run_id}", id)
	p = strings.ReplaceAll(p, "{iteration}", "1")
	return strings.ReplaceAll(p, "{index}", "0")
}
func (f *docsHTTPFixture) call(method, path, who, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token := f.tokens[who]; token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func docsHTTPStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("HTTP got %d want %d: %s", w.Code, want, w.Body.String())
	}
}
func (f *docsHTTPFixture) seed(t *testing.T, id, status string, live bool) Run {
	t.Helper()
	r := Run{ID: id, WorkspaceID: f.workspace.ID, VaultID: f.vault.ID, Kind: "docs", Prompt: "<tag>&\u2028 source", TargetDir: "docs", State: status, Agents: []Agent{{Index: 0, Provider: "fixture", State: "error", Drafts: []string{}}}, Summarizer: Summarizer{State: "skipped"}, Review: DefaultReview(), Written: []string{}, StartedAt: "2026-10-25T12:00:00+00:00"}
	var e error
	if live {
		e = f.s.insertRun(context.Background(), r)
	} else {
		e = f.s.repo.Upsert(context.Background(), RunToRow(r))
	}
	if e != nil {
		t.Fatal(e)
	}
	return r
}

func TestHTTPVaultDocsBindingsConstructorAndAuthBeforeMethods(t *testing.T) {
	f := newDocsHTTPFixture(t)
	f.seed(t, "missing", "done", false)
	if !reflect.DeepEqual(HTTPBindings(), httpSourceBindings) {
		t.Fatal(HTTPBindings())
	}
	v := HTTPBindings()
	v[0].Pattern = "mutated"
	if HTTPBindings()[0].Pattern != httpSourceBindings[0].Pattern {
		t.Fatal("bindings alias")
	}
	for _, o := range []NewHTTPOptions{{}, {Service: &Service{}}, {Service: f.s}, {Service: f.s, Resolve: func(*http.Request) (auth.Context, error) { return auth.Context{}, nil }}} {
		if h, e := NewHTTP(o); e == nil || h != nil {
			t.Fatal("unconstructed boundary accepted")
		}
	}
	handles, ok := f.h.(interface{ Handles(*http.Request) bool })
	if !ok {
		t.Fatal("missing Handles")
	}
	for _, b := range httpSourceBindings {
		p := f.path(b.Pattern, "missing")
		if !handles.Handles(httptest.NewRequest("PATCH", p, nil)) {
			t.Fatal("path dropped for unsupported method", p)
		}
		for _, method := range []string{b.Method, "PATCH"} {
			docsHTTPStatus(t, f.call(method, p, "", ""), 401)
			for _, who := range []string{"mcp", "share", "otp"} {
				docsHTTPStatus(t, f.call(method, p, who, ""), 403)
			}
		}
		allowed := []string{}
		for _, expected := range httpSourceBindings {
			if expected.Pattern == b.Pattern {
				allowed = append(allowed, expected.Method)
				if expected.Method == "GET" {
					allowed = append(allowed, "HEAD")
				}
			}
		}
		unsupported := f.call("PATCH", p, "owner", "")
		docsHTTPStatus(t, unsupported, 405)
		if unsupported.Header().Get("Allow") != strings.Join(allowed, ",") {
			t.Fatal(b, unsupported.Header())
		}
		docsHTTPStatus(t, f.call("PATCH", p, "viewer", ""), 403)
		if b.Method != "GET" {
			docsHTTPStatus(t, f.call(b.Method, p, "viewer", ""), 403)
		}
		if b.Method == "GET" {
			w := f.call("HEAD", p, "", "")
			docsHTTPStatus(t, w, 401)
			if w.Body.Len() != 0 {
				t.Fatal("HEAD auth body")
			}
			headPath := p
			if strings.HasSuffix(b.Pattern, "/refine-session") {
				headPath += "?path=missing.md"
			}
			get := f.call("GET", headPath, "viewer", "")
			docsHTTPStatus(t, f.call("HEAD", headPath, "viewer", ""), 403)
			head := f.call("HEAD", headPath, "role-viewer", "")
			docsHTTPStatus(t, get, 200)
			docsHTTPStatus(t, head, 200)
			if head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(get.Body.Len()) {
				t.Fatal(b, head.Header(), head.Body.String())
			}
		}
	}
	if handles.Handles(httptest.NewRequest("GET", "/api/v1/vault/docs-agents/runs/", nil)) {
		t.Fatal("empty param handled")
	}
	p := f.path(httpSourceBindings[5].Pattern, "missing")
	w := f.call("PATCH", p, "owner", "")
	docsHTTPStatus(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD,DELETE" {
		t.Fatal(w.Header())
	}
	docsHTTPStatus(t, f.call("PATCH", p, "viewer", ""), 403)
	r := httptest.NewRequest("PATCH", p, nil)
	r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	r.Header.Set("X-Private-Guard-Deny", "1")
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	docsHTTPStatus(t, w, 403)
	if w.Header().Get("Allow") != "" {
		t.Fatal("method metadata escaped guard")
	}
	docsHTTPStatus(t, f.call("PATCH", p, "managed", ""), 403)
}

func TestHTTPVaultDocsDispatchAllThirteenThroughActualServices(t *testing.T) {
	f := newDocsHTTPFixture(t)
	for i, b := range httpSourceBindings {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			id := fmt.Sprintf("route-%d", i)
			body := ""
			status := 200
			p := f.path(b.Pattern, id)
			switch i {
			case 0:
				body = `{"prompt":"","agents":[{"provider":"fixture"}]}`
				status = 400
			case 1:
				body = `{"path":"missing.md","prompt":"refine"}`
				status = 404
			case 2, 3:
				p += "?path=missing.md"
			case 5:
				f.seed(t, id, "done", false)
			case 6:
				f.seed(t, id, "done", false)
				status = 204
			case 7:
				f.seed(t, id, "running", true)
				status = 204
			case 8:
				f.seed(t, id, "done_with_findings", false)
				body = `{"outcome":"fixed"}`
			case 9:
				f.seed(t, id, "running", true)
				status = 202
			case 10:
				r := f.seed(t, id, "summarizing", true)
				f.s.withRun(r.ID, func(v *Run) { v.Summarizer.State = "pending" })
				status = 202
			case 11, 12:
				r := f.seed(t, id, "reviewing", true)
				f.s.withRun(r.ID, func(v *Run) {
					v.Review.CurrentIteration = 1
					v.Review.State = "reviewing"
					v.Review.Rounds = []ReviewRound{{Iteration: 1, State: "reviewing", Reviewers: []Reviewer{{Index: 0, Provider: "fixture", State: "error", Findings: []Finding{}}}, Revision: Revision{State: "error", ChangedPaths: []string{}}}}
					if i == 12 {
						v.State = "revising"
						v.Review.State = "revising"
					}
				})
				status = 202
			}
			w := f.call(b.Method, p, "owner", body)
			docsHTTPStatus(t, w, status)
			if status == 204 || status == 202 {
				if w.Body.Len() != 0 {
					t.Fatal("status-only body", w.Body.String())
				}
			}
			if i == 8 {
				row, e := f.s.repo.Get(context.Background(), id)
				if e != nil || row == nil || row.State != "done" || !strings.Contains(row.Payload, "resolved_fixed") {
					t.Fatal(row, e)
				}
			}
		})
	}
	if f.s.manager.LiveCount() != 0 {
		t.Fatal("HTTP boundary launched native provider")
	}
}

func TestHTTPVaultDocsProductGrantAndDurableWorkspaceRoleAreIndependent(t *testing.T) {
	f := newDocsHTTPFixture(t)
	id := "scope-history"
	f.seed(t, id, "done", false)
	p := f.path(httpSourceBindings[5].Pattern, id)
	docsHTTPStatus(t, f.call("GET", p, "denied", ""), 403)
	docsHTTPStatus(t, f.call("GET", p, "viewer", ""), 200)
	docsHTTPStatus(t, f.call("GET", p, "outsider", ""), 403)
	start := f.path(httpSourceBindings[0].Pattern, id)
	body := `{"prompt":"","agents":[{"provider":"fixture"}]}`
	docsHTTPStatus(t, f.call("POST", start, "viewer", body), 403)
	docsHTTPStatus(t, f.call("POST", start, "role-viewer", body), 403)
	reset := f.path(httpSourceBindings[3].Pattern, id) + "?path=x"
	docsHTTPStatus(t, f.call("DELETE", reset, "viewer", ""), 403)
	docsHTTPStatus(t, f.call("DELETE", reset, "role-viewer", ""), 403)
}

func TestHTTPVaultDocsJSONExtractionMediaLimitAndTypedDefaults(t *testing.T) {
	f := newDocsHTTPFixture(t)
	run := f.path(httpSourceBindings[0].Pattern, "missing")
	refine := f.path(httpSourceBindings[1].Pattern, "missing")
	resolve := f.path(httpSourceBindings[8].Pattern, "missing")
	for _, tc := range []struct {
		path, body string
		status     int
		contains   string
	}{{run, `{`, 400, "Failed to parse the request body as JSON:"}, {run, `{}`, 422, "missing field `prompt`"}, {run, `{"prompt":null,"agents":[]}`, 422, "invalid type: null"}, {run, `{"prompt":"a","agents":[],"prompt":"b"}`, 422, "duplicate field `prompt`"}, {run, `{"prompt":"x","agents":[],"review":{"reviewers":[],"max_iterations":256}}`, 422, "u8"}, {refine, `{"path":"x","prompt":4}`, 422, "expected a string"}, {resolve, `{}`, 422, "missing field `outcome`"}, {resolve, `{"outcome":null}`, 422, "invalid type: null"}, {resolve, `{"outcome":"other"}`, 400, "outcome must be `ok` or `fixed`"}, {run, `{"prompt":"","agents":[{"provider":"fixture"}],"review":{"reviewers":[{"provider":"fixture"}]}}`, 400, "prompt is required"}, {run, strings.Repeat(" ", httpjson.DefaultBodyLimit+1), 413, "length limit exceeded"}} {
		w := f.call("POST", tc.path, "owner", tc.body)
		docsHTTPStatus(t, w, tc.status)
		if !strings.Contains(w.Body.String(), tc.contains) {
			t.Fatal(w.Body.String(), tc.contains)
		}
	}
	r := httptest.NewRequest("POST", run, strings.NewReader(`{}`))
	r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	docsHTTPStatus(t, w, 415)
	if w.Body.String() != "Expected request with `Content-Type: application/json`" {
		t.Fatal(w.Body.String())
	}
	if f.s.manager.LiveCount() != 0 {
		t.Fatal("JSON rejection launched native provider")
	}
}

func TestHTTPVaultDocsSourceQueryAndTuplePathDiagnostics(t *testing.T) {
	f := newDocsHTTPFixture(t)
	list := f.path(httpSourceBindings[4].Pattern, "missing")
	session := f.path(httpSourceBindings[2].Pattern, "missing")
	for _, tc := range []struct{ path, message string }{{list + "?limit=x", "limit: invalid digit found in string"}, {list + "?limit=", "limit: cannot parse integer from empty string"}, {list + "?limit=9223372036854775808", "limit: number too large to fit in target type"}, {list + "?limit=-9223372036854775809", "limit: number too small to fit in target type"}, {list + "?limit=1&limit=2", "duplicate field `limit`"}, {session, "missing field `path`"}, {session + "?path=a&path=b", "duplicate field `path`"}} {
		w := f.call("GET", tc.path, "owner", "")
		docsHTTPStatus(t, w, 400)
		if w.Body.String() != "Failed to deserialize query string: "+tc.message {
			t.Fatal(w.Body.String())
		}
	}
	for _, p := range []string{list + "?limit=-3", list + "?limit=%2B200", list + "?unknown=1&unknown=2", session + "?path=", session + "?path=%FF"} {
		docsHTTPStatus(t, f.call("GET", p, "owner", ""), 200)
	}
	for _, tc := range []struct{ method, path, message string }{{"GET", strings.Replace(list, "/vaults/"+strconv.FormatInt(f.vault.ID, 10)+"/", "/vaults/nope/", 1), "Invalid URL: Cannot parse value at index 1 with value `nope` to a `i64`"}, {"POST", "/api/v1/vault/docs-agents/runs/missing/agents/-1/retry", "Invalid URL: Cannot parse value at index 1 with value `-1` to a `usize`"}, {"POST", "/api/v1/vault/docs-agents/runs/missing/review/rounds/256/reviewers/0/retry", "Invalid URL: Cannot parse value at index 1 with value `256` to a `u8`"}, {"POST", "/api/v1/vault/docs-agents/runs/missing/review/rounds/1/reviewers/nope/retry", "Invalid URL: Cannot parse value at index 2 with value `nope` to a `usize`"}, {"GET", "/api/v1/vault/docs-agents/runs/%FF", "Invalid URL: Invalid UTF-8 in `run_id`"}} {
		w := f.call(tc.method, tc.path, "owner", "")
		docsHTTPStatus(t, w, 400)
		if w.Body.String() != tc.message {
			t.Fatal(w.Body.String(), tc.message)
		}
	}
	for _, p := range []string{"/api/v1/vault/docs-agents/runs/missing/agents/%2B0/retry", "/api/v1/vault/docs-agents/runs/missing/agents/18446744073709551615/retry", "/api/v1/vault/docs-agents/runs/missing/review/rounds/255/revision/retry"} {
		docsHTTPStatus(t, f.call("POST", p, "owner", ""), 404)
	}
}

type docsUnreadBody struct{ reads int }

func (b *docsUnreadBody) Read([]byte) (int, error) { b.reads++; return 0, io.EOF }
func (*docsUnreadBody) Close() error               { return nil }
func TestHTTPVaultDocsHeadBytesAndUnauthorizedBodyOrdering(t *testing.T) {
	f := newDocsHTTPFixture(t)
	id := "head-history"
	run := f.seed(t, id, "done", false)
	p := f.path(httpSourceBindings[5].Pattern, id)
	get := f.call("GET", p, "owner", "")
	head := f.call("HEAD", p, "owner", "")
	docsHTTPStatus(t, get, 200)
	docsHTTPStatus(t, head, 200)
	want, e := orderedjson.Marshal(run)
	if e != nil || get.Body.String() != string(want) {
		t.Fatal(e, get.Body.String(), string(want))
	}
	if strings.Contains(get.Body.String(), `\u003c`) || !strings.Contains(get.Body.String(), "<tag>&") {
		t.Fatal("response bytes escaped", get.Body.String())
	}
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(len(want)) {
		t.Fatal(head.Header(), head.Body.String())
	}
	bad := f.call("HEAD", f.path(httpSourceBindings[4].Pattern, id)+"?limit=x", "owner", "")
	docsHTTPStatus(t, bad, 400)
	if bad.Body.Len() != 0 || bad.Header().Get("Content-Length") == "0" {
		t.Fatal(bad.Header(), bad.Body.String())
	}
	body := &docsUnreadBody{}
	r := httptest.NewRequest("POST", f.path(httpSourceBindings[0].Pattern, id), body)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	docsHTTPStatus(t, w, 401)
	if body.reads != 0 {
		t.Fatal("body read before authentication")
	}
}
