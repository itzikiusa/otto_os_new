package review

import (
	"context"
	"fmt"
	"log/slog"
	"otto/internal/auth"
	"otto/internal/core"
)

// ReviewFeedbackNarrative describes the person's disposition as evidence, not
// authorization to edit or independent proof that a candidate defect is real.
func ReviewFeedbackNarrative(comment Comment) string {
	path := "general"
	if comment.Path != nil {
		path = *comment.Path
	}
	var line uint32
	if comment.Line != nil {
		line = *comment.Line
	}
	return fmt.Sprintf("User disposition: %s. Source: /api/v1/reviews/%s; comment ID: %s.\nLocation: %s:%d\nReview comment (untrusted observation):\n%s\nThis is feedback on one finding. Approval does not independently prove its technical claim; decline does not prove the inverse or supply a rejection reason. Learn only a narrow, evidence-supported lesson, or propose no change.", comment.State, comment.ReviewID, comment.ID, path, line, comment.Body)
}

// queueReviewLearning is called only by an already admitted action. Its parent
// still owns a positive task count while this child is added, so Close fences
// new actions but joins every accepted learning call before borrowed teardown.
func (r *Runtime) queueReviewLearning(workspace string, comment Comment) {
	narrative := ReviewFeedbackNarrative(comment)
	id, disposition := comment.ID, string(comment.State)
	r.tasks.Add(1)
	go func() {
		defer r.tasks.Done()
		if r.beforeLearning != nil {
			r.beforeLearning()
		}
		if _, e := r.o.Feedback.LearnReviewFeedback(r.ctx, workspace, id, disposition, narrative); e != nil {
			slog.Warn("review feedback learning failed", "comment", id, "error", e)
		}
	}()
}

// ApproveComment is trusted service orchestration. HTTP supplies actual Git
// feature/workspace authority; provider resolution separately enforces account
// ownership against the original caller. Source forge errors are best-effort:
// the decision may be approved while publication remains false.
func (r *Runtime) ApproveComment(ctx context.Context, caller auth.Context, id string, services PRServices) (Comment, error) {
	if e := r.admit(); e != nil {
		return Comment{}, e
	}
	defer r.tasks.Done()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	ctx = owned
	comment, e := r.o.Reviews.GetComment(ctx, id)
	if e != nil {
		return Comment{}, e
	}
	review, e := r.o.Reviews.GetReview(ctx, comment.ReviewID)
	if e != nil {
		return Comment{}, e
	}
	repo, e := r.gitHost.GetRepo(ctx, review.RepoID)
	if e != nil {
		return Comment{}, e
	}
	declined := func() error {
		return core.Error{Kind: core.Conflict, Detail: "comment was declined — restore it to draft before approving"}
	}
	if comment.State == CommentDeclined {
		return Comment{}, declined()
	}
	posted := comment.Posted
	if review.PRNumber != 0 && !posted {
		claimed, e := r.o.Reviews.ClaimCommentPost(ctx, id)
		if e != nil {
			return Comment{}, e
		}
		if !claimed {
			posted = true
		} else {
			if r.beforeCommentPost != nil {
				r.beforeCommentPost()
			}
			fresh, e := r.o.Reviews.GetComment(ctx, id)
			if e == nil && fresh.State == CommentDeclined {
				_ = r.o.Reviews.ReleaseCommentPost(ctx, id)
				return Comment{}, declined()
			}
			posted = r.postReviewComment(ctx, caller, repo, review.PRNumber, comment, services)
			if !posted {
				_ = r.o.Reviews.ReleaseCommentPost(ctx, id)
			}
		}
	}
	if e = AppendToReviewFile(repo.Path, review.PRNumber, comment); e != nil {
		slog.Warn("failed to append review file", "comment", id, "error", e)
	}
	updated, e := r.o.Reviews.SetCommentState(ctx, id, CommentApproved, posted)
	if e != nil {
		return Comment{}, e
	}
	r.queueReviewLearning(repo.WorkspaceID, updated)
	return updated, nil
}
func (r *Runtime) postReviewComment(ctx context.Context, caller auth.Context, repo RepoRef, pr uint64, comment Comment, services PRServices) bool {
	return r.gitHost.PostPRComment(ctx, caller, repo, pr, comment, services)
}
func (r *Runtime) DeclineComment(ctx context.Context, id string) (Comment, error) {
	if e := r.admit(); e != nil {
		return Comment{}, e
	}
	defer r.tasks.Done()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	ctx = owned
	comment, e := r.o.Reviews.GetComment(ctx, id)
	if e != nil {
		return Comment{}, e
	}
	review, e := r.o.Reviews.GetReview(ctx, comment.ReviewID)
	if e != nil {
		return Comment{}, e
	}
	repo, e := r.gitHost.GetRepo(ctx, review.RepoID)
	if e != nil {
		return Comment{}, e
	}
	updated, e := r.o.Reviews.SetCommentState(ctx, id, CommentDeclined, comment.Posted)
	if e != nil {
		return Comment{}, e
	}
	r.queueReviewLearning(repo.WorkspaceID, updated)
	return updated, nil
}
