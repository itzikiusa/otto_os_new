//go:build otto_review_runtime && otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"os"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/usage/budget"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Root-only: the actual manager launches this owned local executable under the
// real read-only sandbox. It is not a commercial CLI/forge/remote integration.
func TestSourceRuntimeFullReviewUsesManagedSummarizerFindingsAndProof(t *testing.T) {
	for _, emptySummary := range []bool{false, true} {
		t.Run(map[bool]string{false: "managed", true: "empty_summary_fallback"}[emptySummary], func(t *testing.T) {
			script := filepath.Join(t.TempDir(), "private-review-pipeline")
			final := `[{"path":"a.rs","line":1,"severity":"high","body":"private verified finding"}]`
			if emptySummary {
				final = `[]`
			}
			body := `#!/bin/sh
# A real agent TUI disables canonical line buffering. Preserve echo for the
# actual manager paste confirmation, while accepting source long prompt lines.
stty -icanon min 1 time 0
printf 'private pipeline ready\n'
while IFS= read -r line; do
 printf 'private pipeline read\n'
 case "$line" in
 /*otto-review-*.json)
  printf 'private reviewer target=%s\n' "$line"
  printf '[{"path":"a.rs","line":1,"severity":"bug","body":"private verified finding"}]' > "$line.tmp"
  mv "$line.tmp" "$line"
  printf 'private reviewer published\n'
 ;;
 *'Write the COMPLETE JSON array to the temporary file '*)
  target=${line#*temporary file }
  target=${target%% first,*}
  printf 'private summary target=%s\n' "$target"
  printf '%s' '` + final + `' > "$target"
  destination=${target%.tmp}
  mv "$target" "$destination"
  printf 'private summary published\n'
 ;;
 esac
done
`
			must(t, os.WriteFile(script, []byte(body), 0700))
			r, q, _ := newReviewRuntimeFixture(t, map[string]meta.ProviderOverride{"fixture": {Cmd: script, Args: []string{}}})
			// The fake HOME is under wrapper TMPDIR, whose blanket grant is removed by
			// source covers_home. Actual writable artifacts belong inside the workspace.
			r.o.TempDir = filepath.Join(q.RepoPath, "owned-review-artifacts")
			must(t, os.MkdirAll(r.o.TempDir, 0700))
			cfg := WorkflowReviewConfig("fixture", []string{"fixture"}, []string{"private"})
			cfg.TimeoutSeconds = ptr(uint64(10))
			cfg.MaxAttempts = ptr(uint32(1))
			cfg.Summarizer.Provider = "fixture"
			q.ConfigOverride = &cfg
			must(t, os.WriteFile(filepath.Join(q.RepoPath, "a.rs"), []byte("let source_anchor = verify_call();\n"), 0600))
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			var observedMu sync.Mutex
			observed := map[string]*pty.Handle{}
			observeCtx, observeCancel := context.WithCancel(ctx)
			observeDone := make(chan struct{})
			go func() {
				defer close(observeDone)
				tick := time.NewTicker(25 * time.Millisecond)
				defer tick.Stop()
				for {
					row, e := r.o.Reviews.GetReview(observeCtx, q.ReviewID)
					if e == nil {
						for _, a := range row.Agents {
							if a.SessionID != nil {
								if h := r.o.Manager.LiveHandle(*a.SessionID); h != nil {
									observedMu.Lock()
									observed[*a.SessionID] = h
									observedMu.Unlock()
								}
							}
						}
					}
					select {
					case <-observeCtx.Done():
						return
					case <-tick.C:
					}
				}
			}()
			runErr := r.RunReview(ctx, q)
			observeCancel()
			<-observeDone
			if runErr != nil || ctx.Err() != nil {
				diagnosticCtx, diagnosticCancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer diagnosticCancel()
				stored, e := r.o.Reviews.GetReview(diagnosticCtx, q.ReviewID)
				t.Logf("private durable review: %+v error=%v", stored, e)
				observedMu.Lock()
				for id, h := range observed {
					tail := h.Scrollback(300)
					if len(tail) > 4096 {
						tail = tail[len(tail)-4096:]
					}
					t.Logf("private retained PTY %s tail: %q", id, tail)
				}
				observedMu.Unlock()
				entries, e := os.ReadDir(r.o.TempDir)
				t.Logf("private result entries: %v error=%v", entries, e)
				t.Fatalf("private run error=%v caller=%v", runErr, ctx.Err())
			}
			row, e := r.o.Reviews.GetReview(ctx, q.ReviewID)
			must(t, e)
			if row.Status != ReviewDone || len(row.Comments) != 1 || len(row.Agents) != 2 || row.Agents[0].Status != "done" || row.Agents[1].Status != "done" || row.Agents[1].SessionID == nil || row.Agents[1].Fallback != emptySummary {
				t.Fatalf("actual pipeline: %+v", row)
			}
			if row.Comments[0].Body != "private verified finding" {
				t.Fatal(row.Comments)
			}
			findings, e := r.o.Findings.ListForReview(ctx, q.ReviewID)
			must(t, e)
			if len(findings) != 1 {
				t.Fatal(findings)
			}
			assertStoredReviewProof(t, r, ctx, q.ReviewID)
			for _, a := range row.Agents {
				if a.SessionID == nil || r.o.Manager.IsLive(*a.SessionID) {
					t.Fatal("owned pipeline session retained", a)
				}
			}
			entries, e := os.ReadDir(r.o.TempDir)
			must(t, e)
			if len(entries) != 0 {
				t.Fatal("spent artifacts retained", entries)
			}
		})
	}
}

func TestSourceRuntimeEmptyLocalLaunchOwnsActualGitAndCompletesWithoutAgent(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reviewFixtureGit(t, r.o.Home, q.RepoPath, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(q.RepoPath, "a.txt"), []byte("owned\n"), 0600))
	reviewFixtureGit(t, r.o.Home, q.RepoPath, "add", ".")
	reviewFixtureGit(t, r.o.Home, q.RepoPath, "commit", "-qm", "private base")
	r.o.GitOptions = gitservice.Options{Environment: []string{"HOME=" + r.o.Home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}}
	repo, e := r.o.GitStore.GetRepo(ctx, q.RepoID)
	must(t, e)
	budgets, e := budget.New(r.o.Reviews.store, unreadReviewTotals{t})
	must(t, e)
	subscription := r.o.Events.Subscribe()
	defer subscription.Close()
	row, e := r.StartLocalReview(ctx, repo, "main", budgets)
	must(t, e)
	if row.Status != ReviewRunning || row.PRNumber != 0 {
		t.Fatal("source start returns running local row", row)
	}
	for {
		event, e := subscription.Recv(ctx)
		must(t, e)
		if changed, ok := event.(events.ReviewChanged); ok && changed.ReviewID == row.ID && changed.Status == "done" {
			break
		}
	}
	must(t, r.Close(ctx))
	stored, e := r.o.Reviews.GetReview(ctx, row.ID)
	must(t, e)
	if stored.Status != ReviewDone || len(stored.Agents) != 0 || len(stored.Comments) != 0 || r.o.Manager.LiveCount() != 0 {
		t.Fatal(stored)
	}
}
