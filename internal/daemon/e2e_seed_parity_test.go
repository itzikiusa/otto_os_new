package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/findingmodel"
	"otto/internal/findingsrepo"
	"otto/internal/review"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

func seedFixture(t *testing.T, value string) (*bootFixture, string, string, string) {
	t.Helper()
	ctx := context.Background()
	store, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	o := privateFixtureFacts(t)
	o.Environment = []string{"OTTO_E2E=" + value}
	o.apiOrigin = "http://127.0.0.1:65535"
	o.Secrets = secrets.NewFileStore(t.TempDir())
	o.Kubernetes = privateKubernetesAdapters(t, o.Home)
	o.Usage = privateUsageAdapters(o.Home)
	app, e := newApplication(ctx, store, o)
	if e != nil {
		store.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() { app.Close(); store.Close() })
	f := &bootFixture{app, store, o}
	u, token := seedAccount(t, f, "seed-owner", true)
	ws, e := workspaces.New(store).Create(ctx, "Seed", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = store.Writer.ExecContext(ctx, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('seed-repo',?,'Private',?,'2026-01-01T00:00:00Z')`, ws.ID, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	return f, token, ws.ID, u.ID
}
func seedReviewCall(t *testing.T, f *bootFixture, token, ws, extra string) review.Review {
	t.Helper()
	body := `{"repo_id":"seed-repo"` + extra + `}`
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/__e2e/review", body, token, nil)
	status(t, w, 200)
	var r review.Review
	if e := json.Unmarshal(w.Body.Bytes(), &r); e != nil {
		t.Fatal(e)
	}
	return r
}
func TestIntegratedE2ESeedFlagExtractionAndProtectedFallback(t *testing.T) {
	f, token, ws, _ := seedFixture(t, "false")
	base := "/api/v1/workspaces/" + ws + "/__e2e/"
	for _, tail := range []string{"review", "findings"} {
		p := base + tail
		status(t, call(t, f.app.handler, "POST", p, `{}`, "", nil), 401)
		status(t, call(t, f.app.handler, "GET", p, "", "", nil), 401)
		w := call(t, f.app.handler, "GET", p, "", token, nil)
		status(t, w, 405)
		if w.Header().Get("Allow") != "POST" {
			t.Fatal(w.Header())
		}
		status(t, call(t, f.app.handler, "POST", p, "", token, nil), 415)
		status(t, call(t, f.app.handler, "POST", p, `{`, token, nil), 400)
		status(t, call(t, f.app.handler, "POST", p, `{}`, token, nil), 422)
		body := `{"repo_id":"absent"}`
		if tail == "findings" {
			body = `{"repo_id":"absent","review_id":"absent"}`
		}
		w = call(t, f.app.handler, "POST", p, body, token, nil)
		status(t, w, 404)
		if !strings.Contains(w.Body.String(), `not found: not found`) {
			t.Fatal(w.Body.String())
		}
	}
	var n int
	if e := f.store.Reader.QueryRow(`SELECT count(*) FROM pr_reviews`).Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/scratch/__e2e/review", `{}`, token, nil), 404)
	status(t, call(t, f.app.handler, "HEAD", base+"review", "", token, nil), 405)
	status(t, call(t, f.app.handler, "POST", base+"unknown", `{}`, token, nil), 404)
}
func TestE2ESeedFlagSourcePredicate(t *testing.T) {
	for _, v := range []struct {
		s    string
		want bool
	}{{"", false}, {"0", false}, {"false", false}, {"yes", false}, {"1", true}, {"true", true}, {" TRUE \n", true}, {"2", false}, {string([]byte{255}), false}} {
		if got := e2eSeedsEnabled([]string{"OTTO_E2E=" + v.s}); got != v.want {
			t.Fatal(v, got)
		}
	}
	if e2eSeedsEnabled([]string{"OTTO_TEST=1"}) {
		t.Fatal("non-source flag enabled seeds")
	}
}
func TestIntegratedE2ESeedReviewDurabilityCancellationAndPartialFailure(t *testing.T) {
	f, token, ws, _ := seedFixture(t, " TrUe ")
	extra := `,"pr_number":7,"agents":[{"name":"lint","provider":"codex","model":"m","status":"running","note":"active","comment_count":3,"session_id":null,"findings":[]},{"name":"summary","provider":"codex","model":"m","status":"waiting","note":"","comment_count":0}],"prompts":["first","second"],"diff":"private diff","comments":[]`
	r := seedReviewCall(t, f, token, ws, extra)
	if r.Status != review.ReviewRunning || r.PRNumber != 7 || len(r.Agents) != 2 || r.Agents[0].Note != "active" {
		t.Fatal(r)
	}
	prompt, e := f.app.review.repo.GetAgentPrompt(context.Background(), r.ID, 1)
	if e != nil || prompt == nil || *prompt != "second" {
		t.Fatal(prompt, e)
	}
	diff, e := f.app.review.repo.GetDiff(context.Background(), r.ID)
	if e != nil || diff == nil || *diff != "private diff" {
		t.Fatal(diff, e)
	}
	p := "/api/v1/reviews/" + r.ID + "/cancel"
	status(t, call(t, f.app.handler, "POST", p, "", token, nil), 200)
	settled, e := f.app.review.repo.GetReview(context.Background(), r.ID)
	if e != nil || settled.Status != review.ReviewCancelled {
		t.Fatal(settled, e)
	}
	status(t, call(t, f.app.handler, "POST", p, "", token, nil), 409)
	done := seedReviewCall(t, f, token, "ignored-workspace", `,"status":"done","agents":[],"comments":[]`)
	if done.Status != review.ReviewDone || len(done.Agents) != 0 {
		t.Fatal(done)
	}
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/__e2e/review", `{"repo_id":"seed-repo","diff":"retained partial","prompts":["retained prompt"],"status":"invalid"}`, token, nil)
	status(t, w, 400)
	var id string
	if e := f.store.Reader.QueryRow(`SELECT r.id FROM pr_reviews r JOIN review_diffs d ON d.review_id=r.id WHERE d.diff='retained partial'`).Scan(&id); e != nil {
		t.Fatal(e)
	}
	prompt, e = f.app.review.repo.GetAgentPrompt(context.Background(), id, 0)
	if e != nil || prompt == nil || *prompt != "retained prompt" {
		t.Fatal(prompt, e)
	}
}
func TestIntegratedE2ESeedFindingsAllFieldsTransitionsAndDistinctIdentity(t *testing.T) {
	f, token, ws, _ := seedFixture(t, "1")
	r := seedReviewCall(t, f, token, ws, "")
	base := "/api/v1/workspaces/" + ws + "/__e2e/findings"
	ids := map[string]bool{}
	for _, target := range []string{"open", "accepted", "false_positive", "waived", "fixed", "verified", "unknown"} {
		body := fmt.Sprintf(`{"review_id":%q,"repo_id":"seed-repo","pr_number":12,"path":"src/a.go","line":-2,"line_end":9,"severity":"bug","category":"correctness","title":"Seed title","body":"Seed body","evidence":"Evidence","reasoning":"Reasoning","suggested_fix":"Fix","status":%q,"linked_commit":"abc","linked_test":"tests/test.go","requires_human_approval":true}`, r.ID, target)
		w := call(t, f.app.handler, "POST", base, body, token, nil)
		status(t, w, 200)
		var row findingmodel.Finding
		if e := json.Unmarshal(w.Body.Bytes(), &row); e != nil {
			t.Fatal(e)
		}
		want := target
		if want == "unknown" {
			want = "open"
		}
		if string(row.Status) != want || row.Severity != "high" || row.Title != "Seed title" || row.Body != "Seed body" || row.Evidence != "Evidence" || row.AgentReasoningSummary != "Reasoning" || row.SuggestedFix == nil || *row.SuggestedFix != "Fix" || row.Line == nil || *row.Line != uint32(4294967294) || row.LineEnd == nil || *row.LineEnd != 9 || row.Category == nil || *row.Category != "correctness" || row.LinkedCommit == nil || *row.LinkedCommit != "abc" || row.LinkedTest == nil || *row.LinkedTest != "tests/test.go" || !row.RequiresHumanApproval || row.ProducedByAgent == nil || *row.ProducedByAgent != "e2e" {
			t.Fatalf("target %s row %+v", target, row)
		}
		if ids[row.ID] {
			t.Fatal("seed deduplicated", row.ID)
		}
		ids[row.ID] = true
		var n int
		if e := f.store.Reader.QueryRow(`SELECT count(*) FROM finding_events WHERE finding_id=? AND kind='created' AND actor='e2e' AND to_status='open'`, row.ID).Scan(&n); e != nil || n != 1 {
			t.Fatal(n, e)
		}
		stored, e := findingsrepo.New(f.store).GetFull(context.Background(), row.ID)
		if e != nil || stored.Status != row.Status {
			t.Fatal(stored, e)
		}
	}
	body := fmt.Sprintf(`{"review_id":%q,"repo_id":"seed-repo"}`, r.ID)
	for i := 0; i < 2; i++ {
		w := call(t, f.app.handler, "POST", base, body, token, nil)
		status(t, w, 200)
		j := jsonBody(t, w)
		id := j["id"].(string)
		if ids[id] {
			t.Fatal("identical seeds reused id")
		}
		ids[id] = true
		if j["severity"] != "high" || j["title"] != "Seeded finding" || j["body"] != "Seeded body" || j["evidence"] != "seeded evidence" || j["agent_reasoning_summary"] != "seeded reasoning" {
			t.Fatal(j)
		}
	}
}
func TestIntegratedE2ESeedAdmissionAndClose(t *testing.T) {
	f, token, ws, uid := seedFixture(t, "1")
	ctx := context.Background()
	base := "/api/v1/workspaces/" + ws + "/__e2e/review"
	_, ordinary := seedAccount(t, f, "no-feature-grants", false)
	status(t, call(t, f.app.handler, "POST", base, `{"repo_id":"seed-repo"}`, ordinary, nil), 200)
	mcp, e := auth.New(f.store).IssueMCPToken(ctx, uid, nil)
	if e != nil {
		t.Fatal(e)
	}
	s, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws, Kind: sessionmodel.Agent, Provider: "codex", Title: "Private seed test", CWD: t.TempDir(), CreatedBy: uid, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.store).IssueSessionAPIToken(ctx, uid, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := auth.New(f.store).IssueShareToken(ctx, uid, s.ID, auth.Role("viewer"), 60, nil)
	if e != nil {
		t.Fatal(e)
	}
	otp, _, _, e := auth.New(f.store).IssueShareOTPToken(ctx, uid, s.ID, auth.Role("viewer"), 60, nil, "private@example.test")
	if e != nil {
		t.Fatal(e)
	}
	for _, tok := range []string{mcp, managed, share, otp} {
		for _, method := range []string{"POST", "PUT"} {
			status(t, call(t, f.app.handler, method, base, `{`, tok, nil), 403)
		}
	}
	status(t, call(t, f.app.handler, "PUT", "/api/v1/workspaces/scratch/__e2e/review", `{`, mcp, nil), 404)
	var before int
	_ = f.store.Reader.QueryRow(`SELECT count(*) FROM pr_reviews`).Scan(&before)
	f.app.Close()
	status(t, call(t, f.app.handler, "POST", base, `{"repo_id":"seed-repo"}`, token, nil), 503)
	var after int
	_ = f.store.Reader.QueryRow(`SELECT count(*) FROM pr_reviews`).Scan(&after)
	if before != after {
		t.Fatal(before, after)
	}
}
func TestIntegratedE2ESeedBodyIOJoinedAtClose(t *testing.T) {
	f, token, ws, _ := seedFixture(t, "1")
	body := newUsageStalledBody()
	req := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/__e2e/review", nil)
	req.Host = "localhost"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Body = body
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("body never admitted")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(time.Second * 2):
		t.Fatal("Close did not join body")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request survived Close")
	}
}

var _ = http.MethodPost
