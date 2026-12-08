//go:build (darwin || linux) && cgo && !otto_git_plugin_only

package workflows

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/findingsrepo"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/proof"
	"otto/internal/review"
	"otto/internal/sessionmanager"
	"otto/internal/settings"
	"otto/internal/usage/budget"
	"path/filepath"
	"testing"
	"time"
)

func workflowReviewNativeFixture(t *testing.T, pools ...*review.ReviewerPool) (*Service, *Store, *WorkflowReviewHost, string, string) {
	t.Helper()
	s, store, repo, root := gitWorkflowFixture(t)
	ctx := context.Background()
	if _, e := identity.New(store.db).Create(ctx, "private-review-root", "unused-fixture-hash", "Private Review Root", true); e != nil {
		t.Fatal(e)
	}
	home := s.o.Agents.Home
	library := contextengine.NewLibrary(t.TempDir())
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "must-not-run"), Home: home, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runner.Close)
	producer, e := improve.NewRealProposalProducer(orchestrator.NewOrchestrator(runner))
	if e != nil {
		t.Fatal(e)
	}
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: store.db, Events: s.o.Events, Home: home, LibraryRoot: library.Root, Producer: producer})
	if e != nil {
		t.Fatal(e)
	}
	proofs, e := proof.New(proof.Options{Store: store.db, Events: s.o.Events})
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(filepath.Join(root, "owned-review-artifacts"), 0700); e != nil {
		t.Fatal(e)
	}
	var pool *review.ReviewerPool
	if len(pools) > 0 {
		pool = pools[0]
	}
	runtime, e := review.NewRuntime(ctx, review.RuntimeOptions{Pool: pool, Reviews: review.NewRepository(store.db), Users: identity.New(store.db), Workspaces: s.o.Workspaces, GitStore: s.o.Git.Store, Manager: s.o.Agents.Manager, Runs: s.o.Agents.Turns, Registry: s.o.Agents.Providers, Resolver: s.o.Providers, Library: library, Trust: sessionmanager.NewTrustStore(home), Settings: settings.New(store.db), Events: s.o.Events, Findings: findingsrepo.New(store.db), FindingEvents: findingsrepo.NewEvents(store.db), Proof: proofs, Feedback: feedback, Home: home, TempDir: filepath.Join(root, "owned-review-artifacts"), GitOptions: s.o.Git.Options})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := runtime.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	host := &WorkflowReviewHost{Runtime: runtime, Git: s.o.Git, Budgets: s.o.Budget.(*budget.Service), Home: home}
	if e = host.validate(store.db, s.o.Events, s.o.Budget); e != nil {
		t.Fatal(e)
	}
	return s, store, host, repo.ID, root
}
func TestWorkflowReviewActualPrepareCreateCheckpointStartAndAdoption(t *testing.T) {
	s, store, host, repo, root := workflowReviewNativeFixture(t)
	ctx := context.Background()
	node := Node{ID: "review", Kind: "review_run", Name: "Inspect", Params: json.RawMessage(`{"base":"main"}`)}
	wf, e := store.Create(ctx, "w", "actual review association", "", "", Graph{Nodes: []Node{{ID: "start", Kind: "manual_trigger"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := store.CreateRun(ctx, wf.ID, "w", json.RawMessage(`{}`), strPtr("u"))
	if e != nil {
		t.Fatal(e)
	}
	mode := review.FanOut
	request := review.BranchReviewRequest{RepoID: repo, WorktreePath: root, Base: strPtr("main"), ModeOverride: &mode}
	launch, e := s.launchWorkflowReview(ctx, host, run.ID, node, json.RawMessage(`{"ticket":"ABC"}`), nil, 0, "private", request)
	if e != nil {
		t.Fatal(e)
	}
	if launch.ID == "" || !launch.NoChanges || launch.Adopted || launch.Base != "main" {
		t.Fatal(launch)
	}
	select {
	case <-launch.Done:
	default:
		t.Fatal("empty diff spawned an outstanding review")
	}
	cp, e := store.Checkpoint(ctx, run.ID, "review#review.0")
	if e != nil || cp == nil || cp.Status != NodeSuccess || cp.Attempts != 1 {
		t.Fatal(cp, e)
	}
	fields := bindingFields(cp.Input)
	if string(fields["head"]) == `""` || string(fields["diff_sha256"]) == `""` || string(fields["config"]) == "null" {
		t.Fatal(string(cp.Input))
	}
	id, _ := stringSpec(bindingFields(cp.Output), "review_id")
	if id != launch.ID {
		t.Fatal(cp)
	}
	row, e := host.Runtime.Repository().ReviewHead(ctx, id)
	if e != nil || row.Status != review.ReviewDone || len(row.Agents) != 0 {
		t.Fatal(row, e)
	}
	// Source adopts the same completed content/config without a second row/budget.
	adopted, e := s.launchWorkflowReview(ctx, host, run.ID, node, json.RawMessage(`{"ticket":"ABC"}`), nil, 0, "private", request)
	if e != nil || !adopted.Adopted || adopted.ID != launch.ID {
		t.Fatal(adopted, e)
	}
	var count int
	if e = store.db.Reader.QueryRowContext(ctx, "SELECT count(*) FROM pr_reviews WHERE repo_id=?", repo).Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
	// Changing original request changes source checkpoint identity even for same diff.
	next, e := s.launchWorkflowReview(ctx, host, run.ID, node, json.RawMessage(`{"ticket":"CHANGED"}`), nil, 0, "private", request)
	if e != nil || next.Adopted || next.ID == launch.ID {
		t.Fatal(next, e)
	}
	if e = store.db.Reader.QueryRowContext(ctx, "SELECT count(*) FROM pr_reviews WHERE repo_id=?", repo).Scan(&count); e != nil || count != 2 {
		t.Fatal(count, e)
	}
}

func TestWorkflowReviewActualDriverEmptyDiffRejectsFalseGreenAndRetainsGateOutput(t *testing.T) {
	for _, required := range []bool{false, true} {
		t.Run(map[bool]string{false: "report", true: "require_pass"}[required], func(t *testing.T) {
			s, store, host, repo, root := workflowReviewNativeFixture(t)
			s.Close()
			options := s.o
			options.Reviews = host
			owned, e := NewService(options)
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(owned.Close)
			node := Node{ID: "review", Kind: "review_run", Params: encodeRaw(map[string]any{"repo_id": repo, "worktree_path": root, "base": "main", "require_pass": required})}
			ctx := context.Background()
			wf, e := store.Create(ctx, "w", "real review driver", "", "", Graph{Nodes: []Node{node}}, "u")
			if e != nil {
				t.Fatal(e)
			}
			run, e := owned.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{}`)})
			if e != nil {
				t.Fatal(e)
			}
			got := awaitWorkflow(t, store, run.ID)
			awaitOwnedExit(t, owned, run.ID)
			want := RunSuccess
			if required {
				want = RunError
			}
			if got.Status != want || len(got.Nodes) != 1 {
				t.Fatal(got)
			}
			state := got.Nodes[0]
			fields := bindingFields(state.Output)
			if string(fields["no_changes"]) != "true" || string(fields["score"]) != "0" || string(fields["passed"]) != "false" || string(fields["status"]) != `"done"` || string(fields["reason"]) != `"empty diff vs main — nothing was reviewed"` {
				t.Fatal(state, string(state.Output))
			}
			if len(state.ReviewIDs) != 1 || len(state.Sessions) != 0 {
				t.Fatal(state)
			}
			cp, e := store.Checkpoint(ctx, run.ID, "review#review.0")
			if e != nil || cp == nil {
				t.Fatal(cp, e)
			}
			id, _ := stringSpec(bindingFields(cp.Output), "review_id")
			if id != state.ReviewIDs[0] {
				t.Fatal(cp, state)
			}
			row, e := host.Runtime.Repository().ReviewHead(ctx, id)
			if e != nil || row.Status != review.ReviewDone || len(row.Agents) != 0 {
				t.Fatal(row, e)
			}
			if required && (state.Status != NodeError || state.Error == nil || OutcomeError(state.Output) == nil) {
				t.Fatal("gate lost result", state)
			}
		})
	}
}

// The actual private TUI result-file protocol is reused from Review's retained
// runtime_actual_test.go fixture. It never writes Review/Workflow database state.
func TestWorkflowReviewActualManagedDriverFindingsSummarizerAndAssociations(t *testing.T) {
	s, store, host, repo, root := workflowReviewNativeFixture(t)
	if e := os.WriteFile(filepath.Join(root, "a.rs"), []byte("let source_anchor = old_call();\n"), 0600); e != nil {
		t.Fatal(e)
	}
	workflowFixtureGit(t, root, "add", "a.rs")
	workflowFixtureGit(t, root, "commit", "-m", "private review base")
	if e := os.WriteFile(filepath.Join(root, "a.rs"), []byte("let source_anchor = verify_call();\n"), 0600); e != nil {
		t.Fatal(e)
	}
	script := filepath.Join(t.TempDir(), "private-review-tui")
	body := `#!/bin/sh
stty -icanon min 1 time 0
printf 'private pipeline ready\n'
while IFS= read -r line; do
 printf 'private pipeline read\n'
 case "$line" in
 /*otto-review-*.json)
  printf '[{"path":"a.rs","line":1,"severity":"bug","body":"private verified finding"}]' > "$line.tmp"
  mv "$line.tmp" "$line"
  printf 'private reviewer published\n'
 ;;
 *'Write the COMPLETE JSON array to the temporary file '*)
  target=${line#*temporary file }
  target=${target%% first,*}
  printf '[{"path":"a.rs","line":1,"severity":"high","body":"private verified finding"}]' > "$target"
  destination=${target%.tmp}
  mv "$target" "$destination"
  printf 'private summary published\n'
 ;;
 esac
done
`
	if e := os.WriteFile(script, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	provider := "otto-workflow-private-review-provider"
	s.o.Agents.Providers.Reload(map[string]meta.ProviderOverride{provider: {Cmd: script, Args: []string{}}})
	s.Close()
	options := s.o
	options.Reviews = host
	owned, e := NewService(options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(owned.Close)
	params := encodeRaw(map[string]any{"repo_id": repo, "worktree_path": root, "base": "main", "require_pass": true, "reviewers": []any{map[string]any{"lens": "private", "providers": []string{provider}}}, "summarizer": map[string]any{"provider": provider}})
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "actual managed review", "", "", Graph{Nodes: []Node{{ID: "review", Kind: "review_run", Params: params}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := owned.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitManagedWorkflowReview(t, store, run.ID)
	awaitOwnedExit(t, owned, run.ID)
	if got.Status != RunSuccess || len(got.Nodes) != 1 {
		t.Fatal(got)
	}
	node := got.Nodes[0]
	fields := bindingFields(node.Output)
	if string(fields["no_changes"]) != "false" || string(fields["total"]) != "1" || string(fields["open"]) != "1" || string(fields["blocking"]) != "1" || string(fields["score"]) != "80" || string(fields["passed"]) != "true" || string(fields["coverage_complete"]) != "true" {
		t.Fatal(node, string(node.Output))
	}
	if len(node.ReviewIDs) != 1 || len(node.Sessions) != 2 {
		t.Fatal("reviewer+managed summarizer must be attributable", node)
	}
	// Source otto-state/src/reviews.rs54 derives any(fallback).then_some(true):
	// successful managed summary is None, not Some(false).
	row, e := host.Runtime.Repository().GetReview(ctx, node.ReviewIDs[0])
	if e != nil || row.Status != review.ReviewDone || len(row.Comments) != 1 || len(row.Agents) != 2 || row.SummaryFallback != nil {
		t.Fatal(row, e)
	}
	for _, agent := range row.Agents {
		if agent.Status != "done" || agent.SessionID == nil {
			t.Fatal(agent)
		}
	}
	if e = host.Runtime.WaitForReview(ctx, row.ID); e != nil {
		t.Fatal(e)
	}
}

func awaitManagedWorkflowReview(t *testing.T, store *Store, id string) WorkflowRun {
	t.Helper()
	// One reviewer and one summarizer each have the source single-submit
	// confirmation budget; no production deadline or result assertion changes.
	deadline := time.Now().Add(2 * agentrun.SubmitConfirmFor(1))
	for time.Now().Before(deadline) {
		r, e := store.GetRun(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		if r.Status == RunSuccess || r.Status == RunError || r.Status == RunCanceled {
			return r
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("actual reviewer/summarizer did not settle inside their source startup budgets")
	return WorkflowRun{}
}

func TestWorkflowReviewActualFireAndForgetChildStopsAtActiveBudgetDeadline(t *testing.T) {
	pool := review.NewReviewerPool(1)
	release, e := pool.Acquire(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	s, store, host, repo, root := workflowReviewNativeFixture(t, pool)
	if e = os.WriteFile(filepath.Join(root, "changed.txt"), []byte("private changed diff\n"), 0600); e != nil {
		t.Fatal(e)
	}
	s.Close()
	options := s.o
	options.Reviews = host
	clock := newFakeClock()
	options.Clock = clock
	owned, e := NewService(options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(owned.Close)
	reviewNode := Node{ID: "review", Kind: "review_run", Params: encodeRaw(map[string]any{"repo_id": repo, "worktree_path": root, "base": "main", "await": false})}
	wf, e := store.Create(context.Background(), "w", "owned review timeout", "", "", Graph{Nodes: []Node{reviewNode, {ID: "delay", Kind: "delay", Params: json.RawMessage(`{"ms":10000}`)}}, Edges: []Edge{{ID: "next", Source: "review", Target: "delay"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := owned.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	var id string
	eventually(t, func() bool {
		r, e := store.GetRun(context.Background(), run.ID)
		if e != nil || len(r.Nodes) != 2 || r.Nodes[1].Status != NodeRunning || len(r.Nodes[0].ReviewIDs) != 1 || !clock.hasTimer(10*time.Second) || !clock.hasTimer(10*time.Hour) {
			return false
		}
		id = r.Nodes[0].ReviewIDs[0]
		return true
	})
	// A single advance wakes delay and active-budget timers. Hold the actual
	// next durable status read until the owned budget watcher has canceled,
	// so terminal ordering does not depend on goroutine scheduling.
	store.db.Reader.SetMaxOpenConns(1)
	readerCtx, readerCancel := context.WithTimeout(context.Background(), 3*time.Second)
	reader, e := store.db.Reader.Conn(readerCtx)
	readerCancel()
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	owned.mu.Lock()
	activeBudget := owned.budgets[run.ID]
	owned.mu.Unlock()
	if activeBudget == nil {
		t.Fatal("actual budget disappeared before deadline")
	}
	clock.advance(11 * time.Hour)
	eventually(t, func() bool { return activeBudget.ctx.Err() != nil })
	if e = reader.Close(); e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, run.ID)
	awaitOwnedExit(t, owned, run.ID)
	if got.Status != RunError {
		t.Fatal(got)
	}
	status, e := host.Runtime.Repository().ReviewStatus(context.Background(), id)
	if e != nil || status != review.ReviewCancelled {
		t.Fatalf("expired run left admitted fire-and-forget child alive: %s %v", status, e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e = host.Runtime.WaitForReview(ctx, id); e != nil {
		t.Fatal(e)
	}
}
