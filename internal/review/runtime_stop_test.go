//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
)

func TestRuntimeAgentStopPreservesSourceOrphanAndSummarizerBoundaries(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	users, e := r.o.Users.List(ctx)
	must(t, e)
	session, e := sessionsrepo.New(r.o.Reviews.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: q.WorkspaceID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Stored orphan", CWD: q.RepoPath, CreatedBy: users[0].ID})
	must(t, e)
	pending := stateAgent("orphan", "pending")
	pending.SessionID = &session.ID
	summary := stateAgent("summary", "pending")
	must(t, r.o.Reviews.SetAgents(ctx, q.ReviewID, []AgentState{pending, summary}))
	if _, e = r.StopAgent(ctx, q.ReviewID, 0); e == nil || !strings.Contains(e.Error(), "agent is pending") {
		t.Fatal(e)
	}
	if _, e = r.StopAgent(ctx, q.ReviewID, 1); e == nil || !strings.Contains(e.Error(), "the summarizer cannot be stopped") {
		t.Fatal(e)
	}
	if _, e = r.StopAgent(ctx, q.ReviewID, ^uint64(0)); e == nil || !strings.Contains(e.Error(), "no review agent at index") {
		t.Fatal(e)
	}
	must(t, r.o.Reviews.SetStatus(ctx, q.ReviewID, ReviewDone, nil))
	row, e := r.StopAgent(ctx, q.ReviewID, 0)
	must(t, e)
	if row.Status != ReviewDone || row.Agents[0].Status != "error" || row.Agents[0].Note != "stopped by user" {
		t.Fatal(row)
	}
	after, e := r.o.Manager.Get(ctx, session.ID)
	must(t, e)
	if after.Status != sessionmodel.Exited {
		t.Fatal("source individual Stop kills even resumable orphan", after.Status)
	}
}
func TestSourceAgentStopAndRetryPolicies(t *testing.T) {
	for _, status := range []string{"running", "waiting", "pending", "done", "error", "skipped", ""} {
		for _, review := range []ReviewStatus{ReviewRunning, ReviewDone} {
			for _, live := range []bool{false, true} {
				allowed := status == "running" || status == "waiting" || status == "pending" && !live && review != ReviewRunning
				if got := AgentStopBlock(review, status, live); (got == nil) != allowed {
					t.Fatal(review, status, live, got)
				}
			}
		}
	}
	for _, status := range []string{"done", "error", "skipped"} {
		if AgentRetryBlock(ReviewDone, 3, status) != nil || AgentRetryBlock(ReviewRunning, 3, status) == nil {
			t.Fatal(status)
		}
	}
	if got := AgentRetryBlock(ReviewDone, 3, "waiting"); got == nil || *got != "agent 3 is still waiting — stop it before retrying" {
		t.Fatal(got)
	}
}
