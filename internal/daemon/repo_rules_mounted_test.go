package daemon

import (
	"context"
	"otto/internal/access"
	"otto/internal/reporules"
	"otto/internal/secrets"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func repoRulesPrivateFixture(t *testing.T) (*bootFixture, string, string) {
	t.Helper()
	ctx := context.Background()
	s, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	o := privateFixtureFacts(t)
	o.apiOrigin = "http://127.0.0.1:65535"
	o.Secrets = secrets.NewFileStore(t.TempDir())
	if o.Kubernetes == nil {
		o.Kubernetes = privateKubernetesAdapters(t, o.Home)
	}
	if o.Usage == nil {
		o.Usage = privateUsageAdapters(o.Home)
	}
	a, e := newApplication(ctx, s, o)
	if e != nil {
		s.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() { a.Close(); s.Close() })
	f := &bootFixture{a, s, o}
	u, token := seedAccount(t, f, "repo-rules-root", true)
	ws, e := workspaces.New(s).Create(ctx, "Repo Rules", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	return f, token, ws.ID
}
func TestIntegratedRepoRulesSourceRoutesAndContext(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	ctx := context.Background()
	repo := reporules.New(f.store)
	rule, e := repo.Create(ctx, ws, "actor", reporules.NewRule{Title: "Use parameters", Body: "Bind SQL parameters"})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws + "/repo-rules"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), 200)
	toggle := "/api/v1/repo-rules/" + rule.ID + "/toggle"
	status(t, call(t, f.app.handler, "POST", toggle, `{"enabled":false}`, token, nil), 200)
	w, e := workspaces.New(f.store).Get(ctx, ws)
	if e != nil {
		t.Fatal(e)
	}
	_ = w
	rows, e := repo.ListEnabled(ctx, ws)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	status(t, call(t, f.app.handler, "POST", toggle, `{"enabled":true}`, token, nil), 200)
	var block string
	if e = f.store.Reader.QueryRowContext(ctx, `SELECT json_extract(settings_json,'$.context.repo_rules_md') FROM workspaces WHERE id=?`, ws).Scan(&block); e != nil || block != "- **Use parameters**\n  Bind SQL parameters" {
		t.Fatal(block, e)
	}
	status(t, call(t, f.app.handler, "DELETE", "/api/v1/repo-rules/"+rule.ID, "", token, nil), 204)
	if e = f.store.Reader.QueryRowContext(ctx, `SELECT json_extract(settings_json,'$.context.repo_rules_md') FROM workspaces WHERE id=?`, ws).Scan(&block); e != nil || block != "" {
		t.Fatal(block, e)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/repo-rules/missing/toggle", `{}`, token, nil), 422)
	status(t, call(t, f.app.handler, "PURGE", path, "", "", nil), 401)
	status(t, call(t, f.app.handler, "PURGE", path, "", token, nil), 405)
}

func TestIntegratedRepoRulesAuthorityExtractionAndBestEffortContext(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	ctx := context.Background()
	repo := reporules.New(f.store)
	rule, e := repo.Create(ctx, ws, "actor", reporules.NewRule{Title: "Scoped", Body: "Rule"})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws + "/repo-rules"
	toggle := "/api/v1/repo-rules/" + rule.ID + "/toggle"
	viewer, vt := seedAccount(t, f, "repo-rule-viewer", false)
	if e = workspaces.New(f.store).SetMember(ctx, ws, viewer.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	if e = f.app.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Context, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", path, "", vt, nil), 200)
	status(t, call(t, f.app.handler, "HEAD", path, "", vt, nil), 403)
	if e = f.app.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Context, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", toggle, `{"enabled":false}`, vt, nil), 403)
	if e = workspaces.New(f.store).SetMember(ctx, ws, viewer.ID, workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", toggle, `{"enabled":false}`, vt, nil), 200)
	if e = f.app.grants.SetGrants(ctx, viewer.ID, nil); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", path, "", vt, nil), 403)
	for _, body := range []string{`{}`, `{"enabled":null}`, `{"enabled":true,"enabled":false}`} {
		status(t, call(t, f.app.handler, "POST", "/api/v1/repo-rules/missing/toggle", body, token, nil), 422)
	}
	status(t, call(t, f.app.handler, "POST", toggle, `{`, "", nil), 401)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/%FF/repo-rules", "", token, nil), 400)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/scratch/repo-rules", "", token, nil), 404)
	if _, e = f.store.Writer.ExecContext(ctx, `UPDATE workspaces SET settings_json='{"context":{"extra_context_md":"user kept"}}' WHERE id=?`, ws); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", toggle, `{"enabled":true}`, token, nil), 200)
	var extra string
	if e = f.store.Reader.QueryRowContext(ctx, `SELECT json_extract(settings_json,'$.context.extra_context_md') FROM workspaces WHERE id=?`, ws).Scan(&extra); e != nil || extra != "user kept" {
		t.Fatal(extra, e)
	}
	if _, e = f.store.Writer.ExecContext(ctx, `CREATE TRIGGER private_reporules_context_fail BEFORE UPDATE OF settings_json ON workspaces BEGIN SELECT RAISE(ABORT,'private context fail'); END`); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", toggle, `{"enabled":false}`, token, nil), 200)
	got, e := repo.Get(ctx, rule.ID)
	if e != nil || got.Enabled {
		t.Fatal(got, e)
	}
}

func TestIntegratedRepoRulesSourceWireStrings(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	if _, e := reporules.New(f.store).Create(context.Background(), ws, "actor", reporules.NewRule{Title: "<safe>&\u2028", Body: "body"}); e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws+"/repo-rules", "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "<safe>&\u2028") {
		t.Fatal("source strings were HTML/separator escaped", w.Body.String())
	}
}
