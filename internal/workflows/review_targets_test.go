package workflows

import (
	"encoding/json"
	"testing"
)

func TestWorkflowReviewPublishedTargetsLiveBaseAndExplicitPriority(t *testing.T) {
	rid, wt, base := "r", "/work", "release"
	entries := []RepoEntry{{RepoID: &rid, Worktree: &wt, Base: &base}}
	got, logs, handled, e := PublishedWorkflowReviewTargets(json.RawMessage(`{}`), json.RawMessage(`{"repos":[{"repo_id":" r ","worktree":" /work ","base":" stale "}]}`), entries, "/home")
	if e != nil || !handled || len(got) != 1 || got[0].RepoID != "r" || got[0].Worktree != "/work" || got[0].Base == nil || *got[0].Base != "release" || len(logs) != 1 {
		t.Fatal(got, logs, handled, e)
	}
	got, _, handled, e = PublishedWorkflowReviewTargets(json.RawMessage(`{"repo_id":"explicit"}`), json.RawMessage(`{"repos":[{"repo_id":"r","worktree":"/work"}]}`), entries, "/home")
	if e != nil || handled || len(got) != 0 {
		t.Fatal(got, handled, e)
	}
	got, _, handled, e = PublishedWorkflowReviewTargets(json.RawMessage(`{}`), json.RawMessage(`{"repo_id":"ambient","working_directory":"/ambient"}`), entries, "/home")
	if e != nil || !handled || len(got) != 1 || got[0].RepoID != "r" {
		t.Fatal(got, handled, e)
	}
}
func TestWorkflowReviewAllErroredDeclarationsNeverFallback(t *testing.T) {
	failure := "missing branch"
	_, _, handled, e := PublishedWorkflowReviewTargets(json.RawMessage(`{}`), json.RawMessage(`{}`), []RepoEntry{{Repo: "x", Error: &failure}}, "/home")
	if e == nil || !handled {
		t.Fatal(handled, e)
	}
	_, _, handled, e = PublishedWorkflowReviewTargets(json.RawMessage(`{}`), json.RawMessage(`{"worktree":"/published"}`), []RepoEntry{{Repo: "x", Error: &failure}}, "/home")
	if e != nil || handled {
		t.Fatal(handled, e)
	}
}
func TestWorkflowReviewHostRequiresActualDependencies(t *testing.T) {
	var h *WorkflowReviewHost
	if h.validate(nil, nil, nil) == nil {
		t.Fatal("nil accepted")
	}
	if (&WorkflowReviewHost{}).validate(nil, nil, nil) == nil {
		t.Fatal("empty accepted")
	}
}
