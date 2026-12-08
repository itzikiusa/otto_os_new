package skillshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skilleval"
	"otto/internal/skillevalscore"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/skillreview"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func evalHTTPFixture(t *testing.T) (*Handler, Options, *skilleval.Runtime, identity.User, string) {
	t.Helper()
	_, o, u, ws := fixture(t)
	ctx := context.Background()
	home := t.TempDir()
	bus, e := events.NewBus(128)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	reg := meta.NewRegistry(nil, meta.Host{ResolvesOnPath: func(string) bool { return false }, LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		return "", false
	}})
	manager := sessionmanager.New(sessionsrepo.New(o.Store), bus, reg, sessionmanager.Options{Home: home, DataDir: t.TempDir(), PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		panic("private HTTP Eval attempted provider")
	})})
	turns := agentrun.NewService(manager)
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "unavailable-runner"), Home: home, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close()
	t.Cleanup(func() { turns.Close(ctx); manager.ShutdownForRestart(ctx) })
	resolver, e := providerresolve.New(o.Store, reg)
	if e != nil {
		t.Fatal(e)
	}
	library := contextengine.NewLibrary(t.TempDir())
	dir, _ := library.SkillDir("fixture")
	if e = os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: fixture\ndescription: Private fixture\n---\n# Private\n"), 0600); e != nil {
		t.Fatal(e)
	}
	authority, e := proof.New(proof.Options{Store: o.Store, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	scoreOpts := skillevalscore.Options{Store: o.Store, Evals: o.Evals, Proof: authority, Events: bus}
	runtimeOpts := skilleval.RuntimeOptions{Store: o.Store, Evals: o.Evals, Golden: o.Golden, Matrices: o.Matrices, Workspaces: workspaces.New(o.Store), Roles: o.Roles, Manager: manager, Turns: turns, Orchestrator: orchestrator.NewOrchestrator(runner), Registry: reg, Resolver: resolver, Library: library, Trust: sessionmanager.NewTrustStore(home), Proof: authority, Events: bus, Home: home, TempDir: t.TempDir(), ScratchDir: t.TempDir()}
	attachEvalHTTPTestGit(t, o.Store, &scoreOpts, &runtimeOpts)
	scoring, e := skillevalscore.New(scoreOpts)
	if e != nil {
		t.Fatal(e)
	}
	runtimeOpts.Scoring = scoring
	runtime, e := skilleval.NewRuntime(ctx, runtimeOpts)
	if e != nil {
		t.Fatal(e)
	}
	review, e := skillreview.NewRuntime(ctx, skillreview.RuntimeOptions{Store: o.Store, Reviews: skillrepo.NewReviews(o.Store), Workspaces: workspaces.New(o.Store), Roles: o.Roles, Manager: manager, Turns: turns, Orchestrator: orchestrator.NewOrchestrator(runner), Registry: reg, Resolver: resolver, Library: library, Trust: sessionmanager.NewTrustStore(home), Events: bus, Home: home, TempDir: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if e := runtime.Close(c); e != nil {
			t.Error(e)
		}
		if e := review.Close(c); e != nil {
			t.Error(e)
		}
	})
	o.Eval = runtime
	o.Events = bus
	o.Review = review
	h, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	return h, o, runtime, u, ws
}
func evalStatus(t *testing.T, want int, method, path, body string, h *Handler) []byte {
	t.Helper()
	w := request(h, method, path, body)
	if w.Code != want {
		t.Fatalf("%s %s: got%d want%d: %s", method, path, w.Code, want, w.Body.String())
	}
	return w.Body.Bytes()
}
func evalDTO(t *testing.T, v any) string {
	t.Helper()
	b, e := skillmodel.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func TestHTTPActualEvalDependencyRegistrationAndReadCohort(t *testing.T) {
	h, o, _, _, ws := evalHTTPFixture(t)
	if len(h.ActiveBindings()) != 33 {
		t.Fatal(len(h.ActiveBindings()))
	}
	for _, b := range HTTPBindings() {
		if !h.Handles(newHTTPRequest(b.Method, strings.NewReplacer("{id}", "fixture", "{iter_id}", "iteration", "{index}", "0").Replace(b.Pattern))) {
			t.Fatal("configured operation missing", b)
		}
	}
	foreign, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	bad := o
	bad.Events = foreign
	if _, e = New(bad); e == nil {
		t.Fatal("foreign runtime events accepted")
	}
	bad = o
	bad.Events = nil
	if _, e = New(bad); e == nil {
		t.Fatal("runtime without actual events accepted")
	}
	bad = o
	bad.Eval = nil
	old, e := New(bad)
	if e != nil || len(old.ActiveBindings()) != 14 {
		t.Fatal("initial14 changed", e)
	}
	evalStatus(t, 200, "GET", "/api/v1/workspaces/"+ws+"/skill-evaluations", "", h)
	evalStatus(t, 200, "HEAD", "/api/v1/settings/skill-eval", "", h)
	raw := evalStatus(t, 200, "GET", "/api/v1/workspaces/"+ws+"/skill-sources", "", h)
	if !strings.Contains(string(raw), `"name":"fixture"`) {
		t.Fatal(string(raw))
	}
}
func newHTTPRequest(method, path string) *http.Request {
	r, _ := http.NewRequest(method, "http://fixture"+path, nil)
	return r
}
func TestHTTPActualEvalStartSettlesAndSnapshotsMutations(t *testing.T) {
	h, o, runtime, u, ws := evalHTTPFixture(t)
	ctx := context.Background()
	q := skillmodel.StartSkillEvalReq{Mode: "score_only", Target: &skillmodel.EvalTarget{Kind: "path"}}
	raw := evalStatus(t, 200, "POST", "/api/v1/workspaces/"+ws+"/skill-evaluations", evalDTO(t, q), h)
	var admitted skillmodel.SkillEval
	if e := json.Unmarshal(raw, &admitted); e != nil {
		t.Fatal(e)
	}
	if e := runtime.Wait(ctx, admitted.ID); e != nil {
		t.Fatal(e)
	}
	raw = evalStatus(t, 200, "GET", "/api/v1/skill-evaluations/"+admitted.ID, "", h)
	if e := json.Unmarshal(raw, &admitted); e != nil || admitted.Status != skillmodel.EvalError || admitted.Error == nil || !strings.Contains(*admitted.Error, "target.path is required") {
		t.Fatal(admitted, e)
	}
	v, e := o.Evals.CreateEvalEx(ctx, ws, "fixture", "task", "fixture", 1, nil, "score_only", nil, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	it, e := o.Evals.AddIteration(ctx, v.ID, 1, nil, "fixture", "body", "fixture", nil)
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/skill-evaluations/" + v.ID
	ib := base + "/iterations/" + it.ID
	if got := string(evalStatus(t, 200, "GET", ib+"/proof-pack", "", h)); got != `{"exists":false}` {
		t.Fatal(got)
	}
	if got := string(evalStatus(t, 200, "GET", ib+"/diff", "", h)); got != `{"diff":"","truncated":false}` {
		t.Fatal(got)
	}
	evalStatus(t, 200, "GET", ib+"/score", "", h)
	evalStatus(t, 200, "GET", base+"/promote-gate?iteration_id="+it.ID, "", h)
	raw = evalStatus(t, 200, "POST", ib+"/rate", `{"rating":9,"note":"private rating"}`, h)
	var rated skillmodel.SkillEval
	if e = json.Unmarshal(raw, &rated); e != nil || rated.Iterations[0].Scoring == nil || rated.Iterations[0].Scoring.Human.Rating == nil || *rated.Iterations[0].Scoring.Human.Rating != 5 {
		t.Fatal(string(raw), e)
	}
	raw = evalStatus(t, 200, "GET", ib+"/proof-pack", "", h)
	if !strings.Contains(string(raw), `"exists":true`) {
		t.Fatal(string(raw))
	}
	raw = evalStatus(t, 200, "POST", ib+"/regression", `{}`, h)
	var golden skillmodel.GoldenTask
	if e = json.Unmarshal(raw, &golden); e != nil || golden.Origin != "regression" || golden.SourceIterID == nil || *golden.SourceIterID != it.ID {
		t.Fatal(string(raw), e)
	}
	evalStatus(t, 409, "POST", ib+"/agents/%2B18446744073709551615/retry", "", h)
	if e = o.Evals.SetStatus(ctx, v.ID, skillmodel.EvalDone, nil); e != nil {
		t.Fatal(e)
	}
	evalStatus(t, 404, "POST", ib+"/agents/%2B18446744073709551615/retry", "", h)
	w := request(h, "POST", ib+"/agents/18446744073709551616/retry", "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "index 2") {
		t.Fatal(w.Code, w.Body.String())
	}
	evalStatus(t, 200, "POST", base+"/cancel", "", h)
	evalStatus(t, 204, "DELETE", base, "", h)
	evalStatus(t, 404, "GET", base, "", h)
	var n int
	if e = o.Store.Reader.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&n); e != nil || n != 0 {
		t.Fatal("HTTP fixture launched session", n, e)
	}
	_ = u
}
func TestHTTPEvalSummaryAndRootExtractionPrecedence(t *testing.T) {
	h, o, _, _, ws := evalHTTPFixture(t)
	for _, query := range []string{"limit=abc", "limit=4294967296", "limit=", "limit=1&limit=2", "summary=1&summary=true"} {
		w := request(h, "GET", "/api/v1/workspaces/"+ws+"/skill-evaluations?"+query, "")
		if w.Code != 400 {
			t.Fatal(query, w.Code, w.Body.String())
		}
	}
	raw := evalStatus(t, 200, "GET", "/api/v1/workspaces/"+ws+"/skill-evaluations?summary=1&limit=%2B1", "", h)
	if !strings.Contains(string(raw), `"items":[]`) {
		t.Fatal(string(raw))
	}
	cfg := evalStatus(t, 200, "GET", "/api/v1/settings/skill-eval", "", h)
	evalStatus(t, 200, "PUT", "/api/v1/settings/skill-eval", string(cfg), h)
	user, e := identity.New(o.Store).Create(context.Background(), "nonroot-http", "private", "Nonroot", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = o.Grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.SkillEval, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	o.Resolve = func(*http.Request) (auth.Context, error) { return auth.Context{EffectiveUser: user}, nil }
	nonroot, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	evalStatus(t, 400, "PUT", "/api/v1/settings/skill-eval", "{", nonroot)
	evalStatus(t, 422, "PUT", "/api/v1/settings/skill-eval", "null", nonroot)
	evalStatus(t, 403, "PUT", "/api/v1/settings/skill-eval", string(cfg), nonroot)
	evalStatus(t, 403, "POST", "/api/v1/skill-evaluations/missing/promote", `{"iteration_id":"missing","name":"private","source":"tested","force":false}`, nonroot)
	if e = o.Grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.SkillEval, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w := request(nonroot, "OPTIONS", "/api/v1/settings/skill-eval", "")
	if w.Code != 405 || w.Header().Get("Allow") != "GET,HEAD,PUT" {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	w = request(nonroot, "POST", "/api/v1/settings/skill-eval", "")
	if w.Code != 405 {
		t.Fatal("source settings unsupported POST remains View", w.Code, w.Body.String())
	}
}

func TestHTTPEvalLabActualGoldenRunAndMatrixCells(t *testing.T) {
	h, o, runtime, u, ws := evalHTTPFixture(t)
	ctx := context.Background()
	g, e := o.Golden.Create(ctx, ws, ws, skillmodel.GoldenTaskInput{Name: "private golden", Prompt: "task", Skill: "fixture", Tags: []string{}, Enabled: true}, "manual", nil, nil, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	raw := evalStatus(t, 200, "POST", "/api/v1/golden-tasks/"+g.ID+"/run", `{"target":{"kind":"path"}}`, h)
	var v skillmodel.SkillEval
	if e = json.Unmarshal(raw, &v); e != nil {
		t.Fatal(e)
	}
	if e = runtime.Wait(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	v, e = o.Evals.GetEval(ctx, v.ID)
	if e != nil || v.GoldenTaskID == nil || *v.GoldenTaskID != g.ID || v.Status != skillmodel.EvalError {
		t.Fatal(v, e)
	}
	q := skillmodel.StartMatrixReq{Name: "private matrix", Mode: "score_only", Providers: []string{"private-one", "private-two"}, Skills: []skillmodel.SkillSourceReq{{Kind: "library", Reference: "fixture"}}, Prompts: []skillmodel.MatrixPrompt{{Label: "task", Task: "task"}}, Target: &skillmodel.EvalTarget{Kind: "path"}, Iterations: 1}
	raw = evalStatus(t, 200, "POST", "/api/v1/workspaces/"+ws+"/eval-matrices", evalDTO(t, q), h)
	var m skillmodel.EvalMatrix
	if e = json.Unmarshal(raw, &m); e != nil {
		t.Fatal(e)
	}
	rows, e := o.Evals.ListForMatrix(ctx, m.ID)
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	for _, row := range rows {
		if e = runtime.Wait(ctx, row.ID); e != nil {
			t.Fatal(e)
		}
	}
	raw = evalStatus(t, 200, "GET", "/api/v1/eval-matrices/"+m.ID, "", h)
	if e = json.Unmarshal(raw, &m); e != nil || m.Status != "error" || len(m.Cells) != 2 {
		t.Fatal(string(raw), e)
	}
	evalStatus(t, 200, "POST", "/api/v1/eval-matrices/"+m.ID+"/cancel", "", h)
	var sessions int
	if e = o.Store.Reader.QueryRow("SELECT count(*) FROM sessions").Scan(&sessions); e != nil || sessions != 0 {
		t.Fatal("Eval HTTP lab spawned child", sessions, e)
	}
}
func TestHTTPEvalMatrixCancellationPropagatesConcreteReadAndWriteFailures(t *testing.T) {
	h, o, _, u, ws := evalHTTPFixture(t)
	ctx := context.Background()
	m, e := o.Matrices.Create(ctx, ws, "private", "score_only", "repo", []string{}, []string{}, []skillmodel.MatrixPrompt{}, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	v, e := o.Evals.CreateEvalEx(ctx, ws, "fixture", "task", "private", 1, nil, "score_only", nil, &m.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/eval-matrices/" + m.ID + "/cancel"
	if _, e = o.Store.Writer.Exec("UPDATE skill_evals SET created_at='invalid timestamp' WHERE id=?", v.ID); e != nil {
		t.Fatal(e)
	}
	evalStatus(t, 500, "POST", path, "", h)
	check := func(want string) {
		t.Helper()
		got, e := o.Matrices.Get(ctx, m.ID)
		if e != nil || got.Status != want {
			t.Fatal(got, e)
		}
	}
	check("running")
	if _, e = o.Store.Writer.Exec("UPDATE skill_evals SET created_at='2026-10-08T00:00:00Z' WHERE id=?", v.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = o.Store.Writer.Exec(`CREATE TRIGGER private_eval_cancel_failure BEFORE UPDATE OF status ON skill_evals WHEN NEW.status='cancelled' BEGIN SELECT RAISE(ABORT,'private cancel failure');END`); e != nil {
		t.Fatal(e)
	}
	evalStatus(t, 500, "POST", path, "", h)
	check("running")
	if _, e = o.Store.Writer.Exec("DROP TRIGGER private_eval_cancel_failure"); e != nil {
		t.Fatal(e)
	}
	evalStatus(t, 200, "POST", path, "", h)
	check("cancelled")
}
func TestHTTPEvalAdminCredentialAndExtractorGuardOrder(t *testing.T) {
	h, o, _, root, ws := evalHTTPFixture(t)
	sid := "private-managed"
	o.Resolve = func(*http.Request) (auth.Context, error) {
		return auth.Context{EffectiveUser: root, ManagedSessionID: &sid}, nil
	}
	managed, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct{ method, path string }{{"PUT", "/api/v1/settings/skill-eval"}, {"POST", "/api/v1/skill-evaluations/missing/promote"}} {
		w := request(managed, v.method, v.path, "{")
		if w.Code != 403 || !strings.Contains(w.Body.String(), "cannot administer") {
			t.Fatal(v, w.Code, w.Body.String())
		}
	}
	for _, p := range []string{"/api/v1/workspaces/%FF/skill-evaluations", "/api/v1/skill-evaluations/%FF"} {
		w := request(h, "HEAD", p, "")
		if w.Code != 400 || w.Body.Len() != 0 {
			t.Fatal(p, w.Code, w.Body.String())
		}
	}
	user, e := identity.New(o.Store).Create(context.Background(), "private-query-viewer", "private", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = o.Grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.SkillEval, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	o.Resolve = func(*http.Request) (auth.Context, error) { return auth.Context{EffectiveUser: user}, nil }
	viewer, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	w := request(viewer, "GET", "/api/v1/workspaces/"+ws+"/skill-evaluations?summary=1&limit=bad", "")
	if w.Code != 400 {
		t.Fatal("query must reject before missing workspace role", w.Code, w.Body.String())
	}
	evalStatus(t, 403, "GET", "/api/v1/workspaces/"+ws+"/skill-evaluations?summary=1", "", viewer)
}
func TestHTTPEvalFirstInvalidPathSegmentSourceOrder(t *testing.T) {
	h, _, _, _, _ := evalHTTPFixture(t)
	w := request(h, "GET", "/api/v1/skill-evaluations/%FF/iterations/%FE/score", "")
	if w.Code != 400 || w.Body.String() != "Invalid URL: Invalid UTF-8 in `id`" {
		t.Fatal("source must reject first bad captured segment", w.Code, w.Body.String())
	}
}
