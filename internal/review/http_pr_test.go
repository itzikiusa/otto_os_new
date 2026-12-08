//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReviewHTTPPRSourceOptionalBodyBeforeWorkspaceAndBudget(t *testing.T) {
	f := newReviewHTTPFixture(t)
	path := "/api/v1/repos/" + f.q.RepoID + "/prs/9/review"
	// Source optional Json skips non-JSON media, but typed JSON rejects before
	// resolving workspace role. All successful admissions here are canceled before
	// any provider/git work, using the owner's private preparation barrier.
	reviewHTTPStatus(t, f.call("POST", path, "viewer", `{"issue_key":1}`), 422)
	reviewHTTPStatus(t, f.call("POST", path, "viewer", `{}`), 403)
	for _, content := range []string{"application/json", "text/plain"} {
		t.Run(content, func(t *testing.T) {
			f := newReviewHTTPFixture(t)
			path := "/api/v1/repos/" + f.q.RepoID + "/prs/9/review"
			reached, proceed := make(chan struct{}), make(chan struct{})
			f.r.beforePRPrepare = func() { close(reached); <-proceed }
			req := httptest.NewRequest("POST", path, strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+f.tokens["editor"])
			req.Header.Set("Content-Type", content)
			w := httptest.NewRecorder()
			f.h.ServeHTTP(w, req)
			reviewHTTPStatus(t, w, http.StatusOK)
			<-reached
			rows, e := f.r.o.Reviews.ListForPR(context.Background(), f.q.RepoID, 9)
			must(t, e)
			var row Review
			for _, r := range rows {
				if r.Status == ReviewRunning {
					row = r
					break
				}
			}
			if row.ID == "" {
				close(proceed)
				t.Fatal(rows)
			}
			must(t, f.r.Cancel(context.Background(), row.ID))
			close(proceed)
			must(t, f.r.Close(context.Background()))
		})
	}
}
func TestReviewHTTPHandoffExtractsBeforeWorkspaceAndRefusesEmptyActualReview(t *testing.T) {
	f := newReviewHTTPFixture(t)
	path := "/api/v1/reviews/" + f.q.ReviewID + "/handoff"
	reviewHTTPStatus(t, f.call("POST", path, "viewer", `{"provider":4}`), 422)
	reviewHTTPStatus(t, f.call("POST", path, "viewer", `{"provider":"fixture"}`), 403)
	reviewHTTPStatus(t, f.call("POST", path, "editor", `{"provider":"fixture","comment_ids":[]}`), 400)
	if f.r.o.Manager.LiveCount() != 0 {
		t.Fatal("empty handoff launched an agent")
	}
}
func TestReviewHTTPRetriesPreserveActualRoleAndSettledChecks(t *testing.T) {
	f := newReviewHTTPFixture(t)
	path := "/api/v1/reviews/" + f.q.ReviewID
	must(t, f.r.o.Reviews.SetAgents(context.Background(), f.q.ReviewID, []AgentState{stateAgent("reviewer", "running"), stateAgent("summary", "pending")}))
	for _, suffix := range []string{"/agents/0/retry", "/summarizer/retry"} {
		reviewHTTPStatus(t, f.call("POST", path+suffix, "viewer", ""), 403)
	}
	reviewHTTPStatus(t, f.call("POST", path+"/agents/0/retry", "editor", ""), 409)
	reviewHTTPStatus(t, f.call("POST", path+"/summarizer/retry", "editor", ""), 400)
	if f.r.o.Manager.LiveCount() != 0 {
		t.Fatal("unadmitted retry launched an agent")
	}
}
