//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/usage/budget"
	"strings"
	"testing"
)

type reviewHTTPFixture struct {
	r       *Runtime
	q       RunReviewRequest
	h       http.Handler
	tokens  map[string]string
	users   map[string]identity.User
	options HTTPOptions
}

func newReviewHTTPFixture(t *testing.T) *reviewHTTPFixture {
	t.Helper()
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	f := &reviewHTTPFixture{r: r, q: q, tokens: map[string]string{}, users: map[string]identity.User{}}
	for _, name := range []string{"root", "editor", "viewer", "outsider", "denied"} {
		var user identity.User
		var e error
		if name == "root" {
			users, e := r.o.Users.List(ctx)
			must(t, e)
			user = users[0]
		} else {
			user, e = r.o.Users.Create(ctx, name, "private-unused-hash", name, false)
			must(t, e)
		}
		f.users[name] = user
		if name != "denied" {
			must(t, access.NewGrantsRepo(r.o.Reviews.store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Git, Capability: access.Edit}}))
		}
		if name == "editor" || name == "viewer" {
			_, e = r.o.Reviews.store.Writer.ExecContext(ctx, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,?)`, q.WorkspaceID, user.ID, name)
			must(t, e)
		}
		token, _, e := auth.New(r.o.Reviews.store).IssueAPIToken(ctx, user.ID, nil)
		must(t, e)
		f.tokens[name] = token
	}
	budgets, e := budget.New(r.o.Reviews.store, unreadReviewTotals{t})
	must(t, e)
	f.options = HTTPOptions{Runtime: r, Budget: budgets, PRServices: reviewPRServices(t, r), Resolve: func(req *http.Request) (auth.Context, error) {
		return auth.New(r.o.Reviews.store).Authenticate(req.Context(), strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(*http.Request, auth.Context, string) error { return nil }}
	f.h, e = NewHTTP(f.options)
	must(t, e)
	return f
}
func (f *reviewHTTPFixture) call(method, path, user, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.tokens[user])
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	return w
}
func reviewHTTPStatus(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("got%d want%d: %s", w.Code, status, w.Body.String())
	}
}
func TestReviewHTTPActualAuthFeatureRoleAndHeadPrivacy(t *testing.T) {
	f := newReviewHTTPFixture(t)
	path := "/api/v1/reviews/" + f.q.ReviewID
	reviewHTTPStatus(t, f.call("GET", path, "viewer", ""), 200)
	reviewHTTPStatus(t, f.call("GET", path, "outsider", ""), 403)
	reviewHTTPStatus(t, f.call("GET", path, "denied", ""), 403)
	reviewHTTPStatus(t, f.call("GET", path, "", ""), 401)
	for _, name := range []string{"root", "outsider", ""} {
		w := f.call("HEAD", path, name, "")
		if w.Body.Len() != 0 {
			t.Fatal("HEAD leaked response/error bytes", name, w.Body.String())
		}
	}
	reviewHTTPStatus(t, f.call("POST", path+"/cancel", "viewer", ""), 403)
	reviewHTTPStatus(t, f.call("POST", path+"/cancel", "editor", ""), 200)
	reviewHTTPStatus(t, f.call("POST", path+"/cancel", "editor", ""), 409)
}
func TestReviewHTTPConfigExtractionBeforeRootAndStoredSourcePrecedence(t *testing.T) {
	f := newReviewHTTPFixture(t)
	reviewHTTPStatus(t, f.call("PUT", "/api/v1/settings/pr-review", "viewer", `{"agents":null}`), 422)
	cfg := WorkflowReviewConfig("fixture", []string{"fixture"}, []string{"private"})
	raw, e := orderedjson.Marshal(cfg)
	must(t, e)
	reviewHTTPStatus(t, f.call("PUT", "/api/v1/settings/pr-review", "viewer", string(raw)), 403)
	reviewHTTPStatus(t, f.call("PUT", "/api/v1/settings/pr-review", "root", string(raw)), 200)
	reviewHTTPStatus(t, f.call("PUT", "/api/v1/settings/pr-review/presets", "root", `[{"id":"x","name":"Private","config":`+string(raw)+`}]`), 200)
	path := "/api/v1/repos/" + f.q.RepoID + "/review-config"
	reviewHTTPStatus(t, f.call("PUT", path, "viewer", `{"config":null,"preset_id":null}`), 403)
	reviewHTTPStatus(t, f.call("PUT", path, "editor", `{"preset_id":"missing"}`), 400)
	reviewHTTPStatus(t, f.call("PUT", path, "editor", `{"preset_id":"x"}`), 200)
	w := f.call("GET", path, "viewer", "")
	reviewHTTPStatus(t, w, 200)
	var got map[string]json.RawMessage
	must(t, json.Unmarshal(w.Body.Bytes(), &got))
	if string(got["scope"]) != `"preset"` || string(got["preset_name"]) != `"Private"` {
		t.Fatal(w.Body.String())
	}
	reviewHTTPStatus(t, f.call("DELETE", path, "editor", ""), 200)
}
func TestReviewHTTPGuardThenScopeBeforeFeatureAndRejectBodyUntouched(t *testing.T) {
	f := newReviewHTTPFixture(t)
	scopeAuth := auth.Context{EffectiveUser: f.users["root"], Scope: &auth.SessionScope{}}
	called := false
	f.options.Resolve = func(*http.Request) (auth.Context, error) { return scopeAuth, nil }
	f.options.Guard = func(req *http.Request, a auth.Context, pattern string) error {
		called = true
		if !auth.RequestIsAgent(req.Context()) {
			t.Fatal("scope credential wrongly human")
		}
		return core.Error{Kind: core.Forbidden, Detail: "private managed guard wins"}
	}
	h, e := NewHTTP(f.options)
	must(t, e)
	req := httptest.NewRequest("PUT", "/api/v1/settings/pr-review", &untouchedReviewBody{t: t})
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if !called || !strings.Contains(w.Body.String(), "private managed guard wins") {
		t.Fatal(w.Body.String())
	}
	f.options.Resolve = func(*http.Request) (auth.Context, error) { a := scopeAuth; a.MCPOnly = true; return a, nil }
	called = false
	h, e = NewHTTP(f.options)
	must(t, e)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/settings/pr-review", nil))
	if called || !strings.Contains(w.Body.String(), "mcp-restricted token") {
		t.Fatal(w.Body.String())
	}
}

type untouchedReviewBody struct{ t *testing.T }

func (b *untouchedReviewBody) Read([]byte) (int, error) {
	b.t.Fatal("rejected body read")
	return 0, nil
}
func TestReviewHTTPRequiresActualRuntimeAuthenticationAndGuard(t *testing.T) {
	if _, e := NewHTTP(HTTPOptions{}); e == nil {
		t.Fatal("missing actual dependencies accepted")
	}
}

func TestReviewHTTPLocalLaunchExtractsThenChecksRoleAndActualBudget(t *testing.T) {
	f := newReviewHTTPFixture(t)
	ctx := context.Background()
	budgets, e := budget.New(f.r.o.Reviews.store, unreadReviewTotals{t})
	must(t, e)
	f.options.Budget = budgets
	f.h, e = NewHTTP(f.options)
	must(t, e)
	path := "/api/v1/repos/" + f.q.RepoID + "/local-review"
	reviewHTTPStatus(t, f.call("POST", path, "viewer", `{}`), 422)
	reviewHTTPStatus(t, f.call("POST", path, "viewer", `{"base":"main"}`), 403)
	must(t, f.r.o.Settings.Put(ctx, budget.SettingsKey, json.RawMessage(`{"enforce":null}`)))
	w := f.call("POST", path, "editor", `{"base":"main"}`)
	reviewHTTPStatus(t, w, 400)
	if !strings.Contains(w.Body.String(), "Budget exceeded — review blocked") {
		t.Fatal(w.Body.String())
	}
	rows, e := f.r.o.Reviews.ListForPR(ctx, f.q.RepoID, 0)
	must(t, e)
	if len(rows) != 0 {
		t.Fatal("blocked launch created review", rows)
	}
}

func TestReviewHTTPAgentStopUsesEditorAndSourceSlotRules(t *testing.T) {
	f := newReviewHTTPFixture(t)
	ctx := context.Background()
	must(t, f.r.o.Reviews.SetAgents(ctx, f.q.ReviewID, []AgentState{stateAgent("reviewer", "running"), stateAgent("summary", "pending")}))
	path := "/api/v1/reviews/" + f.q.ReviewID + "/agents/"
	reviewHTTPStatus(t, f.call("POST", path+"0/stop", "viewer", ""), 403)
	reviewHTTPStatus(t, f.call("POST", path+"1/stop", "editor", ""), 409)
	w := f.call("POST", path+"0/stop", "editor", "")
	reviewHTTPStatus(t, w, 202)
	var row Review
	must(t, json.Unmarshal(w.Body.Bytes(), &row))
	if row.Status != ReviewRunning || row.Agents[0].Status != "error" || row.Agents[0].Note != "stopped by user" {
		t.Fatal(row)
	}
	reviewHTTPStatus(t, f.call("POST", path+"0/stop", "editor", ""), 409)
	reviewHTTPStatus(t, f.call("POST", path+"bad/stop", "editor", ""), 400)
}

func TestReviewHTTPCommentDecisionsAreBodylessAuthorizedAndDurable(t *testing.T) {
	f := newReviewHTTPFixture(t)
	c := reviewComment(t, f.r, f.q.RepoID, 0)
	path := "/api/v1/pr-review-comments/" + c.ID
	for _, action := range []string{"approve", "decline"} {
		for _, who := range []string{"viewer", "outsider", "denied"} {
			reviewHTTPStatus(t, f.call("POST", path+"/"+action, who, "{not-json"), 403)
		}
		reviewHTTPStatus(t, f.call("POST", path+"/"+action, "", "{not-json"), 401)
	}
	w := f.call("POST", path+"/approve", "editor", "{not-json")
	reviewHTTPStatus(t, w, 200)
	var approved Comment
	must(t, json.Unmarshal(w.Body.Bytes(), &approved))
	if approved.State != CommentApproved || approved.Posted {
		t.Fatal(approved)
	}
	w = f.call("POST", path+"/decline", "editor", "{not-json")
	reviewHTTPStatus(t, w, 200)
	var declined Comment
	must(t, json.Unmarshal(w.Body.Bytes(), &declined))
	if declined.State != CommentDeclined || declined.Posted {
		t.Fatal(declined)
	}
	reviewHTTPStatus(t, f.call("POST", path+"/approve", "editor", ""), 409)
	waitReviewLearning(t, f.r)
}
