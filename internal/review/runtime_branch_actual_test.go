//go:build otto_review_runtime && otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"os"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/runwithottorepo"
	"otto/internal/usage/budget"
	"path/filepath"
	"testing"
	"time"
)

// Coordinator only: genuine owned Git repos, no installed/commercial provider.
// The nonempty case holds the actual reviewer pool until cancellation, so no
// reviewer child can start while durable launch and join are verified.
func TestSourceBranchLaunchActualGitAssociationEmptyAndNonempty(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty", true: "changed"}[changed], func(t *testing.T) {
			r, q, _ := newReviewRuntimeFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			git := func(args ...string) string { return reviewFixtureGit(t, r.o.Home, q.RepoPath, args...) }
			git("init", "-q", "-b", "main")
			file := filepath.Join(q.RepoPath, "a.rs")
			must(t, os.WriteFile(file, []byte("old\n"), 0600))
			git("add", ".")
			git("commit", "-qm", "private source base")
			head := git("rev-parse", "HEAD")
			if changed {
				must(t, os.WriteFile(file, []byte("new\n"), 0600))
			}
			r.o.GitOptions = gitservice.Options{Environment: []string{"HOME=" + r.o.Home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}}
			local := gitservice.New(q.RepoPath, r.o.GitOptions)
			diff, x := local.ReviewDiffText(ctx, head)
			must(t, x)
			local.Close()
			users, x := r.o.Users.List(ctx)
			must(t, x)
			runs := runwithottorepo.NewRepository(r.o.Reviews.store)
			run, x := runs.Create(ctx, runwithottorepo.NewRun{WorkspaceID: q.WorkspaceID, SourceKind: runwithottorepo.SourceFinding, SourceRef: "private", Mode: runwithottorepo.SingleAgent, OriginKind: runwithottorepo.OriginUI, CreatedBy: users[0].ID, RepoID: &q.RepoID})
			must(t, x)
			budgets, x := budget.New(r.o.Reviews.store, unreadReviewTotals{t})
			must(t, x)
			held, x := r.o.Pool.Acquire(ctx)
			must(t, x)
			defer held()
			sub := r.o.Events.Subscribe()
			defer sub.Close()
			launch, x := r.LaunchBranchReview(ctx, BranchReviewRequest{RepoID: q.RepoID, WorktreePath: q.RepoPath, Base: &head, ConfigOverride: q.ConfigOverride, ForRun: &run.ID}, budgets, runs)
			must(t, x)
			got, x := runs.Get(ctx, run.ID)
			must(t, x)
			if got.ReviewID == nil || *got.ReviewID != launch.ReviewID || launch.NoChanges == changed || launch.DiffBytes != uint64(len(diff)) || launch.Resolved.DiffRef != head {
				t.Fatal(got, launch, len(diff))
			}
			notice, x := sub.Recv(ctx)
			must(t, x)
			ev, ok := notice.(events.ReviewChanged)
			if !ok || ev.ReviewID != launch.ReviewID {
				t.Fatal(notice)
			}
			got, x = runs.Get(ctx, run.ID)
			must(t, x)
			if got.ReviewID == nil || *got.ReviewID != launch.ReviewID {
				t.Fatal("announcement preceded durable run association", got)
			}
			if changed {
				must(t, r.Cancel(ctx, launch.ReviewID))
			}
			select {
			case <-launch.Done:
			case <-ctx.Done():
				t.Fatal("actual accepted attempt not joined", ctx.Err())
			}
			if r.o.Manager.LiveCount() != 0 {
				t.Fatal("held source reviewer unexpectedly spawned")
			}
			if !changed {
				row, x := r.o.Reviews.GetReview(ctx, launch.ReviewID)
				must(t, x)
				if row.Status != ReviewDone || len(row.Agents) != 0 || len(row.Comments) != 0 {
					t.Fatal(row)
				}
			}
		})
	}
}
