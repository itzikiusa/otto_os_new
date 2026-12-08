package workflows

import (
	"encoding/json"
	"testing"
)

func TestWorkflowReviewPublishedTargetRepoIdentityPrecedesWorktreeMatch(t *testing.T) {
	id, other, wt, otherWT, base := "r", "other", "/work", "/different", "release"
	entries := []RepoEntry{{RepoID: &id, Worktree: &otherWT}, {RepoID: &other, Worktree: &wt, Base: &base}}
	targets, logs, handled, e := PublishedWorkflowReviewTargets(json.RawMessage(`{}`), json.RawMessage(`{"repos":[{"repo_id":"r","worktree":"/work","base":"threaded"}]}`), entries, "/home")
	if e != nil || !handled || len(targets) != 1 || targets[0].Base == nil || *targets[0].Base != "threaded" || len(logs) != 0 {
		t.Fatal(targets, logs, handled, e)
	}
}
