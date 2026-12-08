package skillshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) (*Handler, Options, identity.User, string) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "skills.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	u, e := identity.New(s).Create(ctx, "root", "unused", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(s).Create(ctx, "private", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	o := Options{Store: s, Roles: access.NewRoleChecker(s), Grants: access.NewGrantsRepo(s), Golden: skillrepo.NewGoldenTasks(s), Matrices: skillrepo.NewMatrices(s), Evals: skillrepo.NewEvals(s), Resolve: func(*http.Request) (auth.Context, error) { return auth.Context{EffectiveUser: u}, nil }, Guard: func(*http.Request, auth.Context, string) error { return nil }}
	h, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	return h, o, u, ws.ID
}
func request(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestGoldenQueryUsesSourceFormLastValueAndLiteralMalformedEscapes(t *testing.T) {
	h, o, u, ws := fixture(t)
	ctx := context.Background()
	for _, key := range []string{"semi;colon", "%GG", "\ufffd\ufffd"} {
		_, e := o.Golden.Create(ctx, ws, key, skillmodel.GoldenTaskInput{Name: "private", Prompt: "x", Tags: []string{}}, "manual", nil, nil, u.ID)
		if e != nil {
			t.Fatal(e)
		}
	}
	for _, query := range []string{"repo_key=wrong&repo_key=semi;colon", "repo_key=%GG", "repo_key=%FF%FF"} {
		w := request(h, "GET", "/api/v1/workspaces/"+ws+"/golden-tasks?"+query, "")
		if w.Code != 200 {
			t.Fatal(query, w.Code, w.Body.String())
		}
		var rows []skillmodel.GoldenTask
		if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 1 {
			t.Fatal(query, len(rows), e)
		}
	}
}
func TestLabAuthorizationAndExtractorOrdering(t *testing.T) {
	h, o, u, ws := fixture(t)
	// Source typed extraction precedes the workspace role handler gate.
	viewer, e := identity.New(o.Store).Create(context.Background(), "reader", "unused", "Reader", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = o.Grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.SkillEval, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	o.Resolve = func(*http.Request) (auth.Context, error) { return auth.Context{EffectiveUser: viewer}, nil }
	h, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	w := request(h, "POST", "/api/v1/workspaces/"+ws+"/golden-tasks", `{"name":"x","name":"y","prompt":`)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "duplicate field") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "POST", "/api/v1/workspaces/"+ws+"/golden-tasks", `{"name":"x","prompt":"y"}`)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "GET", "/api/v1/golden-tasks/missing", "")
	if w.Code != 404 {
		t.Fatal("source row lookup precedes workspace role", w.Code, w.Body.String())
	}
	// Central managed guard wins over malformed JSON and scope.
	o.Resolve = func(*http.Request) (auth.Context, error) {
		return auth.Context{EffectiveUser: u, Scope: &auth.SessionScope{OTPPending: true}}, nil
	}
	o.Guard = func(*http.Request, auth.Context, string) error { return forbidden("private managed guard") }
	h, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	w = request(h, "POST", "/api/v1/workspaces/"+ws+"/golden-tasks", "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "private managed guard") {
		t.Fatal(w.Code, w.Body.String())
	}
	o.Guard = func(*http.Request, auth.Context, string) error { return nil }
	h, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	w = request(h, "POST", "/api/v1/workspaces/"+ws+"/golden-tasks", "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "email-OTP") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestMatrixReadViewRequiresExactCellCountAndSettlesSourceStatuses(t *testing.T) {
	h, o, u, ws := fixture(t)
	ctx := context.Background()
	m, e := o.Matrices.Create(ctx, ws, "private", "generate", ws, []string{"a", "b"}, []string{"skill"}, []skillmodel.MatrixPrompt{{Label: "task"}}, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	dims := [3]string{"a", "skill", "task"}
	a, e := o.Evals.CreateEvalEx(ctx, ws, "skill", "task", "a", 1, map[string]any{}, "generate", nil, &m.ID, &dims)
	if e != nil {
		t.Fatal(e)
	}
	if e = o.Evals.SetStatus(ctx, a.ID, skillmodel.EvalDone, nil); e != nil {
		t.Fatal(e)
	}
	read := func() skillmodel.EvalMatrix {
		t.Helper()
		w := request(h, "GET", "/api/v1/eval-matrices/"+m.ID, "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var got skillmodel.EvalMatrix
		if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil {
			t.Fatal(e)
		}
		return got
	}
	if v := read(); v.Status != "running" || len(v.Cells) != 1 {
		t.Fatal("missing cells must not settle", v)
	}
	dims[0] = "b"
	b, e := o.Evals.CreateEvalEx(ctx, ws, "skill", "task", "b", 1, map[string]any{}, "generate", nil, &m.ID, &dims)
	if e != nil {
		t.Fatal(e)
	}
	if v := read(); v.Status != "running" || len(v.Cells) != 2 {
		t.Fatal("running cell must not settle", v)
	}
	if e = o.Evals.SetStatus(ctx, b.ID, skillmodel.EvalCancelled, nil); e != nil {
		t.Fatal(e)
	}
	if v := read(); v.Status != "error" || len(v.Cells) != 2 || v.Cells[1].Provider == "" {
		t.Fatal(v)
	}
	stored, e := o.Matrices.Get(ctx, m.ID)
	if e != nil || stored.Status != "error" {
		t.Fatal(stored, e)
	}
}

func TestMatrixReadPreservesSourceBestEffortViewOnly(t *testing.T) {
	h, o, u, ws := fixture(t)
	ctx := context.Background()
	matrix := func() skillmodel.EvalMatrix {
		t.Helper()
		m, e := o.Matrices.Create(ctx, ws, "private", "generate", ws, []string{"a"}, []string{"s"}, []skillmodel.MatrixPrompt{{Label: "p"}}, u.ID)
		if e != nil {
			t.Fatal(e)
		}
		return m
	}
	m := matrix()
	dims := [3]string{"a", "s", "p"}
	ev, e := o.Evals.CreateEvalEx(ctx, ws, "s", "task", "a", 1, map[string]any{}, "generate", nil, &m.ID, &dims)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Store.Writer.Exec("UPDATE skill_evals SET created_at='invalid timestamp' WHERE id=?", ev.ID); e != nil {
		t.Fatal(e)
	}
	w := request(h, "GET", "/api/v1/eval-matrices/"+m.ID, "")
	if w.Code != 200 {
		t.Fatal("source read-view alone unwraps cell read failure", w.Code, w.Body.String())
	}
	var view skillmodel.EvalMatrix
	if e = json.Unmarshal(w.Body.Bytes(), &view); e != nil || len(view.Cells) != 0 || view.Status != "running" {
		t.Fatal(view, e)
	}
	if _, e = o.Store.Writer.Exec("UPDATE skill_evals SET created_at='2026-10-08T00:00:00Z' WHERE id=?", ev.ID); e != nil {
		t.Fatal(e)
	}
	if e = o.Evals.SetStatus(ctx, ev.ID, skillmodel.EvalDone, nil); e != nil {
		t.Fatal(e)
	}
	if _, e = o.Store.Writer.Exec("CREATE TRIGGER independent_reject_matrix_settle BEFORE UPDATE OF status ON eval_matrices BEGIN SELECT RAISE(ABORT,'private settle failure'); END"); e != nil {
		t.Fatal(e)
	}
	w = request(h, "GET", "/api/v1/eval-matrices/"+m.ID, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = json.Unmarshal(w.Body.Bytes(), &view); e != nil || view.Status != "done" {
		t.Fatal(view, e)
	}
	stored, e := o.Matrices.Get(ctx, m.ID)
	if e != nil || stored.Status != "running" {
		t.Fatal("source view ignores settle failure but actual DB must remain running", stored, e)
	}
}

func TestConstructorRejectsForeignRepositoriesAndInventoryIsCopied(t *testing.T) {
	h, o, _, _ := fixture(t)
	foreign, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "foreign.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	for _, change := range []func(*Options){func(v *Options) { v.Golden = skillrepo.NewGoldenTasks(foreign) }, func(v *Options) { v.Matrices = skillrepo.NewMatrices(foreign) }, func(v *Options) { v.Evals = skillrepo.NewEvals(foreign) }, func(v *Options) { v.Roles = access.NewRoleChecker(foreign) }, func(v *Options) { v.Grants = access.NewGrantsRepo(foreign) }} {
		copy := o
		change(&copy)
		if _, e = New(copy); e == nil {
			t.Fatal("foreign authority accepted")
		}
	}
	if len(h.ActiveBindings()) != 7 {
		t.Fatal("repository-only explicit bindings", len(h.ActiveBindings()))
	}
	rows := HTTPBindings()
	rows[0].Method = "mutated"
	if HTTPBindings()[0].Method == "mutated" {
		t.Fatal("inventory mutation escaped")
	}
}

func TestUnsupportedActiveMethodAuthenticatesAndUsesOriginalWritePolicy(t *testing.T) {
	_, o, _, ws := fixture(t)
	o.Resolve = func(*http.Request) (auth.Context, error) { return auth.Context{}, core.Error{Kind: core.Unauthorized} }
	h, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws + "/golden-tasks"
	w := request(h, "PUT", path, "{")
	if w.Code != 401 {
		t.Fatal("authentication must precede method fallback", w.Code, w.Body.String())
	}
	user, e := identity.New(o.Store).Create(context.Background(), "method-reader", "unused", "Reader", false)
	if e != nil {
		t.Fatal(e)
	}
	o.Resolve = func(*http.Request) (auth.Context, error) { return auth.Context{EffectiveUser: user}, nil }
	if e = o.Grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.SkillEval, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	h, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	w = request(h, "PUT", path, "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "skill_eval:edit") {
		t.Fatal("neighbor GET must not classify originalPUT", w.Code, w.Body.String())
	}
	if e = o.Grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.SkillEval, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	w = request(h, "PUT", path, "{")
	if w.Code != 405 {
		t.Fatal("authorized unavailablemethod405 without body/workspacehandler", w.Code, w.Body.String())
	}
}
