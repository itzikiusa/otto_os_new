//go:build (darwin || linux) && cgo

package workflows

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/review"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkflowReviewActualFireAndForgetChildStopsOnCancelAndClose(t *testing.T) {
	for _, stop := range []string{"cancel", "close"} {
		t.Run(stop, func(t *testing.T) {
			pool := review.NewReviewerPool(1)
			release, e := pool.Acquire(context.Background())
			if e != nil {
				t.Fatal(e)
			}
			defer release()
			s, store, host, repo, root := workflowReviewNativeFixture(t, pool)
			if e = os.WriteFile(filepath.Join(root, "changed.txt"), []byte("actual private review diff\n"), 0600); e != nil {
				t.Fatal(e)
			}
			s.Close()
			options := s.o
			options.Reviews = host
			owned, e := NewService(options)
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(owned.Close)
			node := Node{ID: "review", Kind: "review_run", Params: encodeRaw(map[string]any{"repo_id": repo, "worktree_path": root, "base": "main", "await": false})}
			ctx := context.Background()
			wf, e := store.Create(ctx, "w", "owned review cancellation", "", "", Graph{Nodes: []Node{node, {ID: "delay", Kind: "delay", Params: json.RawMessage(`{"ms":10000}`)}}, Edges: []Edge{{ID: "next", Source: "review", Target: "delay"}}}, "u")
			if e != nil {
				t.Fatal(e)
			}
			run, e := owned.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{}`)})
			if e != nil {
				t.Fatal(e)
			}
			var id string
			eventually(t, func() bool {
				r, e := store.GetRun(ctx, run.ID)
				if e != nil || len(r.Nodes) != 2 || r.Nodes[1].Status != NodeRunning || len(r.Nodes[0].ReviewIDs) != 1 {
					return false
				}
				id = r.Nodes[0].ReviewIDs[0]
				return true
			})
			if stop == "cancel" {
				if _, e = owned.Cancel(ctx, run.ID); e != nil {
					t.Fatal(e)
				}
				awaitOwnedExit(t, owned, run.ID)
			} else {
				done := make(chan struct{})
				go func() { owned.Close(); close(done) }()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("workflow Close did not join its blocked actual review child")
				}
			}
			status, e := host.Runtime.Repository().ReviewStatus(ctx, id)
			if e != nil || status != review.ReviewCancelled {
				t.Fatal(status, e)
			}
			joined, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if e = host.Runtime.WaitForReview(joined, id); e != nil {
				t.Fatal(e)
			}
			row, e := host.Runtime.Repository().ReviewHead(ctx, id)
			if e != nil {
				t.Fatal(e)
			}
			for _, agent := range row.Agents {
				if agent.SessionID != nil {
					t.Fatal("held reviewer pool permitted a provider process", agent)
				}
			}
		})
	}
}

func TestWorkflowReviewActualFireAndForgetTransfersAfterNormalFinish(t *testing.T) {
	pool := review.NewReviewerPool(1)
	release, e := pool.Acquire(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	s, store, host, repo, root := workflowReviewNativeFixture(t, pool)
	if e = os.WriteFile(filepath.Join(root, "changed.txt"), []byte("actual private diff\n"), 0600); e != nil {
		t.Fatal(e)
	}
	s.Close()
	options := s.o
	options.Reviews = host
	owned, e := NewService(options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(owned.Close)
	ctx := context.Background()
	node := Node{ID: "review", Kind: "review_run", Params: encodeRaw(map[string]any{"repo_id": repo, "worktree_path": root, "base": "main", "await": false})}
	wf, e := store.Create(ctx, "w", "review transfer", "", "", Graph{Nodes: []Node{node}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := owned.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, run.ID)
	awaitOwnedExit(t, owned, run.ID)
	if got.Status != RunSuccess || len(got.Nodes) != 1 || len(got.Nodes[0].ReviewIDs) != 1 {
		t.Fatal(got)
	}
	id := got.Nodes[0].ReviewIDs[0]
	status, e := host.Runtime.Repository().ReviewStatus(ctx, id)
	if e != nil || status != review.ReviewRunning {
		t.Fatal("normal finish canceled transferred child", status, e)
	}
	fields := bindingFields(got.Nodes[0].Output)
	// Source engine.rs659 uses all(reviewers), which is true for an empty
	// row before the accepted worker publishes agents; pending rows make it
	// false. Both snapshots are source-valid. Status must still prevent pass.
	coverage := string(fields["coverage_complete"])
	if string(fields["status"]) != `"running"` || string(fields["passed"]) != "false" || (coverage != "true" && coverage != "false") || string(fields["score"]) != "100" || string(fields["reason"]) != `"review did not complete (status: running)"` {
		t.Fatal(got.Nodes[0])
	}
	if e = host.Runtime.Cancel(ctx, id); e != nil {
		t.Fatal(e)
	}
	joined, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if e = host.Runtime.WaitForReview(joined, id); e != nil {
		t.Fatal(e)
	}
}
