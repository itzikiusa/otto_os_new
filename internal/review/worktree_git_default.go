//go:build !otto_git_plugin_only

package review

import (
	"context"
	"otto/internal/gitservice"
	"otto/internal/transcript"
	"strings"
)

// MaterializePRWorktree uses only the actual shared hardened git service.
// Its caller owns the explicit artifact root and repo-scoped credential.
func MaterializePRWorktree(ctx context.Context, git *gitservice.LocalGit, temp, id string, pr uint64, source, head *string, suffix string, credential *gitservice.TransportCredential) *PRWorktree {
	_, _ = git.Fetch(ctx, credential)
	var expected *string
	if head != nil {
		h := trim(*head)
		if h != "" {
			expected = &h
		}
	}
	path := transcript.JoinPath(temp, "otto-review-wt-"+id+suffix)
	branch := "otto-review-" + id + suffix
	_ = git.WorktreeRemove(ctx, path)
	isHead := func(ref string) bool {
		if expected == nil {
			return true
		}
		full, e := git.RevParse(ctx, ref)
		return e == nil && SHAMatches(full, *expected)
	}
	candidates := []string{}
	if source != nil && *source != "" {
		base := "origin/" + *source
		if isHead(base) {
			candidates = append(candidates, base)
		}
	}
	var reviewRef *string
	if len(candidates) == 0 {
		if h, e := git.FetchPRHead(ctx, pr, expected, credential); e == nil {
			if isHead(h) {
				if strings.HasPrefix(h, "refs/otto/pr-review/") {
					ref := h
					reviewRef = &ref
				}
				candidates = append(candidates, h)
			} else if strings.HasPrefix(h, "refs/otto/pr-review/") {
				_ = git.DeletePRReviewRef(context.WithoutCancel(ctx), h)
			}
		}
	}
	if len(candidates) == 0 && expected != nil && isHead(*expected) {
		candidates = append(candidates, *expected)
	}
	for _, h := range candidates {
		if git.WorktreeAdd(ctx, path, branch, h) == nil {
			return &PRWorktree{Path: path, Branch: branch, ReviewRef: reviewRef}
		}
	}
	if reviewRef != nil {
		_ = git.DeletePRReviewRef(context.WithoutCancel(ctx), *reviewRef)
	}
	return nil
}

func TeardownPRWorktree(ctx context.Context, git *gitservice.LocalGit, wt PRWorktree) {
	_ = git.WorktreeRemove(ctx, wt.Path)
	_ = git.DeleteBranch(ctx, wt.Branch, true)
	if wt.ReviewRef != nil {
		_ = git.DeletePRReviewRef(ctx, *wt.ReviewRef)
	}
}
