package review

import (
	"context"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func reviewRepo(t *testing.T) (*Repository, *state.Store) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return NewRepository(s), s
}
func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func stateAgent(n, status string) AgentState {
	return AgentState{Name: n, Provider: "claude", Status: status}
}
func newReview(t *testing.T, r *Repository) Review {
	t.Helper()
	v, e := r.CreateReview(context.Background(), "r", 7)
	must(t, e)
	return v
}
func TestSourceReviewRunContextRoundTripsAndArtifactsCleanup(t *testing.T) {
	r, _ := reviewRepo(t)
	ctx := context.Background()
	v := newReview(t, r)
	got, e := r.GetRunContext(ctx, v.ID)
	must(t, e)
	if got != nil {
		t.Fatal(got)
	}
	c := RunContext{SourceBranch: ptr("feature/a"), Cwd: ptr("/tmp/wt")}
	must(t, r.SetRunContext(ctx, v.ID, c))
	c.HeadSHA = ptr("abc1234")
	must(t, r.SetRunContext(ctx, v.ID, c))
	got, e = r.GetRunContext(ctx, v.ID)
	must(t, e)
	if !reflect.DeepEqual(got, &c) {
		t.Fatal(got)
	}
	for _, i := range []uint64{0, 1} {
		s, e := r.GetAgentPrompt(ctx, v.ID, i)
		must(t, e)
		if s != nil {
			t.Fatal(s)
		}
		must(t, r.SetAgentPrompt(ctx, v.ID, i, "first"))
		must(t, r.SetAgentPrompt(ctx, v.ID, i, "second"))
		s, e = r.GetAgentPrompt(ctx, v.ID, i)
		must(t, e)
		if s == nil || *s != "second" {
			t.Fatal(s)
		}
	}
	d, e := r.GetDiff(ctx, v.ID)
	must(t, e)
	if d != nil {
		t.Fatal(d)
	}
	must(t, r.SetDiff(ctx, v.ID, "a"))
	must(t, r.SetDiff(ctx, v.ID, "b"))
	d, e = r.GetDiff(ctx, v.ID)
	must(t, e)
	if d == nil || *d != "b" {
		t.Fatal(d)
	}
	must(t, r.DeleteRunArtifacts(ctx, v.ID))
	d, e = r.GetDiff(ctx, v.ID)
	must(t, e)
	p, e := r.GetAgentPrompt(ctx, v.ID, 0)
	must(t, e)
	if d != nil || p != nil {
		t.Fatal(d, p)
	}
	got, e = r.GetRunContext(ctx, v.ID)
	must(t, e)
	if got == nil {
		t.Fatal("source cleanup preserves context")
	}
}
func TestSourceReviewRetryClaimsExcludeEachOther(t *testing.T) {
	r, _ := reviewRepo(t)
	ctx := context.Background()
	v := newReview(t, r)
	ok, e := r.TryBeginRerun(ctx, v.ID)
	must(t, e)
	if ok {
		t.Fatal("running claimed")
	}
	must(t, r.SetStatus(ctx, v.ID, ReviewDone, nil))
	must(t, r.SetAgents(ctx, v.ID, []AgentState{stateAgent("a", "done"), stateAgent("summary", "done")}))
	ok, e = r.ClaimAgentRetry(ctx, v.ID, 0, stateAgent("a", "pending"))
	must(t, e)
	if !ok {
		t.Fatal("first claim")
	}
	ok, e = r.ClaimAgentRetry(ctx, v.ID, 0, stateAgent("a", "pending"))
	must(t, e)
	if ok {
		t.Fatal("double claim")
	}
	ok, e = r.TryBeginRerun(ctx, v.ID)
	must(t, e)
	if ok {
		t.Fatal("live reviewer permits summary")
	}
	must(t, r.SetAgentAt(ctx, v.ID, 0, stateAgent("a", "done")))
	must(t, r.SetAgentAt(ctx, v.ID, 1, stateAgent("summary", "running")))
	ok, e = r.TryBeginRerun(ctx, v.ID)
	must(t, e)
	if !ok {
		t.Fatal("summary excludes itself")
	}
	ok, e = r.TryBeginRerun(ctx, v.ID)
	must(t, e)
	if ok {
		t.Fatal("double summary")
	}
	ok, e = r.ClaimAgentRetry(ctx, v.ID, 0, stateAgent("a", "pending"))
	must(t, e)
	if ok {
		t.Fatal("running review permits agentretry")
	}
}
func TestSourceReviewAgentConcurrentUpdatesAndFallback(t *testing.T) {
	r, _ := reviewRepo(t)
	ctx := context.Background()
	v := newReview(t, r)
	must(t, r.SetAgents(ctx, v.ID, []AgentState{stateAgent("a", "pending"), stateAgent("b", "pending"), stateAgent("summary", "pending")}))
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for n := 0; n < 10; n++ {
				if e := r.SetAgentAt(ctx, v.ID, uint64(i), stateAgent(string(rune('a'+i)), "done")); e != nil {
					errs <- e
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		must(t, e)
	}
	a := stateAgent("summary", "done")
	a.Fallback = true
	must(t, r.SetAgentAt(ctx, v.ID, 2, a))
	got, e := r.GetReview(ctx, v.ID)
	must(t, e)
	if got.Agents[0].Status != "done" || got.Agents[1].Status != "done" || got.SummaryFallback == nil || !*got.SummaryFallback {
		t.Fatal(got)
	}
	status, agents, e := r.ReviewAgents(ctx, v.ID)
	must(t, e)
	if status != got.Status || !reflect.DeepEqual(agents, got.Agents) {
		t.Fatal(status, agents)
	}
	must(t, r.SetAgents(ctx, v.ID, nil))
	got, e = r.GetReview(ctx, v.ID)
	must(t, e)
	if got.SummaryFallback != nil || got.Agents == nil {
		t.Fatal(got)
	}
}
func TestSourceReviewBootSweepsAndCancellation(t *testing.T) {
	r, _ := reviewRepo(t)
	ctx := context.Background()
	v := newReview(t, r)
	must(t, r.SetAgents(ctx, v.ID, []AgentState{stateAgent("a", "pending"), stateAgent("s", "pending")}))
	settled := newReview(t, r)
	must(t, r.SetStatus(ctx, settled.ID, ReviewDone, nil))
	must(t, r.SetAgents(ctx, settled.ID, []AgentState{stateAgent("a", "pending"), stateAgent("b", "done"), stateAgent("c", "waiting"), stateAgent("summary", "done")}))
	n, e := r.FailOrphanedAgents(ctx, "restart")
	must(t, e)
	if n != 2 {
		t.Fatal(n)
	}
	got, e := r.GetReview(ctx, settled.ID)
	must(t, e)
	if got.Agents[0].Status != "error" || got.Agents[0].Note != "restart" || got.Agents[1].Status != "done" || got.Agents[2].Status != "error" {
		t.Fatal(got)
	}
	n, e = r.FailOrphanedAgents(ctx, "restart")
	must(t, e)
	if n != 0 {
		t.Fatal(n)
	}
	got, e = r.GetReview(ctx, v.ID)
	must(t, e)
	if got.Agents[0].Status != "pending" {
		t.Fatal(got)
	}
	n, e = r.FailRunning(ctx, "restarted")
	must(t, e)
	if n != 1 {
		t.Fatal(n)
	}
	must(t, r.SetStatus(ctx, v.ID, ReviewCancelled, nil))
	must(t, r.SetStatus(ctx, v.ID, ReviewDone, nil))
	must(t, r.SetStatus(ctx, v.ID, ReviewError, ptr("late failure")))
	status, e := r.ReviewStatus(ctx, v.ID)
	must(t, e)
	if status != ReviewCancelled {
		t.Fatal(status)
	}
	must(t, r.SetStatus(ctx, v.ID, ReviewRunning, nil))
	must(t, r.SetStatus(ctx, v.ID, ReviewDone, nil))
	status, e = r.ReviewStatus(ctx, v.ID)
	must(t, e)
	if status != ReviewDone {
		t.Fatal(status)
	}
}
func TestSourceReviewCommentEditAndPostGuards(t *testing.T) {
	r, _ := reviewRepo(t)
	ctx := context.Background()
	v := newReview(t, r)
	c, e := r.AddComment(ctx, v.ID, ptr("a.rs"), ptr(uint32(1)), CommentWarn, "orig")
	must(t, e)
	edit, e := r.EditUnpostedComment(ctx, c.ID, ptr("edited"), false)
	must(t, e)
	if edit == nil || edit.Body != "edited" {
		t.Fatal(edit)
	}
	_, e = r.SetCommentState(ctx, c.ID, CommentDeclined, false)
	must(t, e)
	edit, e = r.EditUnpostedComment(ctx, c.ID, ptr("x"), false)
	must(t, e)
	if edit != nil {
		t.Fatal(edit)
	}
	edit, e = r.EditUnpostedComment(ctx, c.ID, ptr("again"), true)
	must(t, e)
	if edit == nil || edit.State != CommentDraft || edit.Body != "again" {
		t.Fatal(edit)
	}
	ok, e := r.ClaimCommentPost(ctx, c.ID)
	must(t, e)
	if !ok {
		t.Fatal(ok)
	}
	ok, e = r.ClaimCommentPost(ctx, c.ID)
	must(t, e)
	if ok {
		t.Fatal(ok)
	}
	must(t, r.ReleaseCommentPost(ctx, c.ID))
	ok, e = r.ClaimCommentPost(ctx, c.ID)
	must(t, e)
	if !ok {
		t.Fatal(ok)
	}
	_, e = r.SetCommentState(ctx, c.ID, CommentApproved, true)
	must(t, e)
	edit, e = r.EditUnpostedComment(ctx, c.ID, ptr("y"), false)
	must(t, e)
	if edit != nil {
		t.Fatal(edit)
	}
	edit, e = r.EditUnpostedComment(ctx, c.ID, nil, true)
	must(t, e)
	if edit != nil {
		t.Fatal(edit)
	}
	d, e := r.AddComment(ctx, v.ID, nil, nil, CommentInfo, "draft")
	must(t, e)
	n, e := r.DeleteDraftComments(ctx, v.ID)
	must(t, e)
	if n != 1 {
		t.Fatal(n, d)
	}
	got, e := r.GetReview(ctx, v.ID)
	must(t, e)
	if len(got.Comments) != 1 || !got.Comments[0].Posted {
		t.Fatal(got)
	}
}
func TestSourceReviewHeadsWorkspaceAndLatest(t *testing.T) {
	r, s := reviewRepo(t)
	ctx := context.Background()
	for _, ws := range []string{"w1", "w2"} {
		_, e := s.Writer.ExecContext(ctx, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES(?,?,?,'2026-01-01T00:00:00Z')`, ws, ws, "/tmp/"+ws)
		must(t, e)
	}
	for _, v := range []struct{ id, ws string }{{"ra", "w1"}, {"rb", "w2"}} {
		_, e := s.Writer.ExecContext(ctx, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES(?,?,?,?,'2026-01-01T00:00:00Z')`, v.id, v.ws, v.id, "/tmp/"+v.id)
		must(t, e)
	}
	for i, v := range []struct{ id, repo, at string }{{"old", "ra", "2026-01-01T00:00:00Z"}, {"new", "ra", "2026-02-01T00:00:00Z"}, {"other", "rb", "2026-03-01T00:00:00Z"}} {
		_, e := s.Writer.ExecContext(ctx, `INSERT INTO pr_reviews(id,repo_id,pr_number,status,created_at) VALUES(?,?,7,'done',?)`, v.id, v.repo, v.at)
		must(t, e)
		_, e = r.AddComment(ctx, v.id, nil, nil, CommentInfo, "x")
		must(t, e)
		_ = i
	}
	head, e := r.ReviewHead(ctx, "new")
	must(t, e)
	if len(head.Comments) != 0 {
		t.Fatal(head)
	}
	heads, e := r.RecentHeadsInWorkspace(ctx, "w1", 1)
	must(t, e)
	if len(heads) != 1 || heads[0].ID != "new" || len(heads[0].Comments) != 0 {
		t.Fatal(heads)
	}
	got, e := r.LatestForPR(ctx, "ra", 7)
	must(t, e)
	if got == nil || got.ID != "new" || len(got.Comments) != 1 {
		t.Fatal(got)
	}
	all, e := r.ListForPR(ctx, "ra", 7)
	must(t, e)
	if len(all) != 2 || all[1].ID != "old" {
		t.Fatal(all)
	}
	got, e = r.LatestForPR(ctx, "ra", 9)
	must(t, e)
	if got != nil {
		t.Fatal(got)
	}
}
func TestReviewRepositoryRejectsMalformedTypedAgentsAndPreservesLeap(t *testing.T) {
	r, s := reviewRepo(t)
	ctx := context.Background()
	v := newReview(t, r)
	_, e := s.Writer.ExecContext(ctx, `UPDATE pr_reviews SET agents_json=?,created_at=? WHERE id=?`, `[{"name":"a","provider":"claude","model":"","status":"running","note":"","comment_count":-1}]`, "2016-12-31T23:59:60.123456789Z", v.ID)
	must(t, e)
	got, e := r.GetReview(ctx, v.ID)
	must(t, e)
	if len(got.Agents) != 0 || got.CreatedAt.RFC3339() != "2016-12-31T23:59:60.123456789+00:00" {
		t.Fatal(got)
	}
	n, e := r.FailOrphanedAgents(ctx, "restart")
	must(t, e)
	if n != 0 {
		t.Fatal(n)
	}
	var count int
	must(t, s.Reader.QueryRowContext(ctx, `SELECT count(*) FROM pr_reviews`).Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
}

func ptr[T any](v T) *T { return &v }
