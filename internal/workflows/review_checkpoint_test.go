package workflows

import (
	"encoding/json"
	"otto/internal/review"
	"testing"
)

func TestWorkflowReviewCheckpointFreezesOriginalRequestAndActualSnapshot(t *testing.T) {
	cfg := review.WorkflowReviewConfig("codex", nil, nil)
	mode := review.FanOut
	iteration := uint64(3)
	snapshot := review.BranchReviewSnapshot{Request: review.BranchReviewRequest{RepoID: "repo", WorktreePath: "/work", ConfigOverride: &cfg, ModeOverride: &mode}, Resolved: review.ResolvedBase{Branch: "main", DiffRef: "refs/remotes/origin/main"}, Head: "abc", DiffSHA256: "hash"}
	cp := WorkflowReviewCheckpoint(Node{ID: "review#3", Kind: "review_run", Name: "Review", Params: json.RawMessage(`{"threshold":80}`)}, json.RawMessage(`{"ticket":"ABC"}`), &iteration, 2, "label", snapshot)
	if cp.NodeID != "review#3#review.2" || cp.LoopID != "review" || cp.Iteration != 3 || cp.StepIndex != 2 || cp.Name != "Review — label" || cp.Status != NodePending || cp.Attempts != 0 {
		t.Fatal(cp)
	}
	fields := bindingFields(cp.Input)
	if string(fields["base"]) != `"refs/remotes/origin/main"` || string(fields["head"]) != `"abc"` || string(fields["diff_sha256"]) != `"hash"` {
		t.Fatal(string(cp.Input))
	}
	request := bindingFields(fields["request"])
	if string(bindingFields(request["input"])["ticket"]) != `"ABC"` || string(request["iteration"]) != "3" || string(request["target"]) != "2" {
		t.Fatal(string(cp.Input))
	}
	if _, ok := bindingFields(request["params"])["threshold"]; !ok {
		t.Fatal("original request not frozen")
	}
	snapshot.Head = "changed"
	if string(bindingFields(cp.Input)["head"]) != `"abc"` {
		t.Fatal("snapshot alias")
	}
}
