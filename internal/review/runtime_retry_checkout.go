package review

import (
	"context"
	"os"
	"otto/internal/core"
	"otto/internal/fsidentity"
	"otto/internal/transcript"
	"strings"
)

func sameReviewDir(a, b string) bool {
	x, e := fsidentity.Canonical(a)
	y, f := fsidentity.Canonical(b)
	if e == nil && f == nil {
		return x == y
	}
	return strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}
func (r *Runtime) retryCheckout(ctx context.Context, repo RepoRef, id string, pr uint64, suffix string, services PRServices) (*PRWorktree, error) {
	rc, e := r.o.Reviews.GetRunContext(ctx, id)
	if pr != 0 {
		if e != nil {
			return nil, e
		}
		if rc == nil || rc.HeadSHA == nil || *rc.HeadSHA == "" {
			return nil, core.Error{Kind: core.Conflict, Detail: "review revision is unavailable — start a new review"}
		}
		wt := r.gitHost.MaterializePRWorktreeForRepo(ctx, repo, r.o.TempDir, id, pr, rc.SourceBranch, rc.HeadSHA, suffix, services)
		if wt == nil {
			return nil, core.Error{Kind: core.Conflict, Detail: "the original reviewed revision cannot be checked out — start a new review"}
		}
		return wt, nil
	}
	// For branch retries nil means the user's original repository checkout. A
	// borrowed checkout is represented without an owned branch and never removed.
	if e != nil || rc == nil {
		return nil, nil
	}
	head := rc.HeadSHA
	if head != nil && *head == "" {
		head = nil
	}
	if rc.Cwd != nil {
		if info, e := os.Stat(*rc.Cwd); e == nil && info.IsDir() {
			if sameReviewDir(*rc.Cwd, repo.Path) {
				return &PRWorktree{Path: *rc.Cwd}, nil
			}
			at, e := r.gitHost.RevParseHead(ctx, *rc.Cwd)
			if head == nil || e == nil && SHAMatches(at, *head) {
				return &PRWorktree{Path: *rc.Cwd}, nil
			}
		}
	}
	if head != nil {
		path := transcript.JoinPath(r.o.TempDir, "otto-review-wt-"+id+suffix)
		branch := "otto-review-" + id + suffix
		if r.gitHost.MaterializeLocalRetryWorktree(ctx, repo.Path, path, branch, *head) {
			return &PRWorktree{Path: path, Branch: branch}, nil
		}
	}
	return nil, nil
}
func (r *Runtime) releaseRetryCheckout(repo RepoRef, wt *PRWorktree) {
	if wt == nil || wt.Branch == "" {
		return
	}
	ctx := context.WithoutCancel(r.ctx)
	r.gitHost.TeardownPRWorktreeForRepo(ctx, repo.Path, *wt)
}
