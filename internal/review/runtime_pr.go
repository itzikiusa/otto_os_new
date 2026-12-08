package review

import (
	"context"
	"fmt"
	"log/slog"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/usage/budget"
	"reflect"
)

type StartReviewRequest struct {
	IssueAccountID *string `json:"issue_account_id"`
	IssueKey       *string `json:"issue_key"`
	Context        *string `json:"context"`
}

func (s PRServices) validate() error {
	if s.Secrets == nil || s.Issues == nil || s.Clients == nil {
		return core.Error{Kind: core.Invalid, Detail: "PR review requires actual secrets, issue repository and shared client pool"}
	}
	v := reflect.ValueOf(s.Secrets)
	switch v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		if v.IsNil() {
			return core.Error{Kind: core.Invalid, Detail: "PR review requires actual secrets"}
		}
	}
	return nil
}

// StartPRReview accepts owned preparation before returning a running row. Caller
// feature/workspace authorization belongs to the HTTP host; account ownership
// is checked against the captured caller by the actual shared provider resolver.
func (r *Runtime) StartPRReview(ctx context.Context, caller auth.Context, repo RepoRef, number uint64, request StartReviewRequest, budgets *budget.Service, services PRServices) (Review, error) {
	if e := r.admit(); e != nil {
		return Review{}, e
	}
	launched := false
	defer func() {
		if !launched {
			r.tasks.Done()
		}
	}()
	if e := services.validate(); e != nil {
		return Review{}, e
	}
	setup, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	if e := ReviewBudgetGate(setup, repo.WorkspaceID, budgets); e != nil {
		return Review{}, e
	}
	row, e := r.o.Reviews.CreateReview(setup, repo.ID, number)
	if e != nil {
		return Review{}, e
	}
	a, release := r.registerAttempt(r.ctx, row.ID)
	request.IssueAccountID = clonePRString(request.IssueAccountID)
	request.IssueKey = clonePRString(request.IssueKey)
	request.Context = clonePRString(request.Context)
	r.emit(repo.WorkspaceID, row.ID, nil, string(ReviewRunning))
	q := RunReviewRequest{ReviewID: row.ID, RepoID: repo.ID, WorkspaceID: repo.WorkspaceID, PRNumber: number}
	launched = true
	go func() {
		defer r.tasks.Done()
		defer release()
		defer func() {
			if p := recover(); p != nil {
				slog.Warn("PR review task panicked", "review", row.ID, "panic", p)
			}
		}()
		if r.beforePRPrepare != nil {
			r.beforePRPrepare()
		}
		e := r.runAttempt(q, a, func(ctx context.Context, q RunReviewRequest) (RunReviewRequest, func(), error) {
			return r.preparePR(ctx, q, caller, request, services)
		})
		if e != nil {
			slog.Warn("PR review failed", "review", row.ID, "error", e)
		}
	}()
	return row, nil
}
func clonePRString(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func (r *Runtime) preparePR(ctx context.Context, q RunReviewRequest, caller auth.Context, request StartReviewRequest, services PRServices) (RunReviewRequest, func(), error) {
	repo, e := r.gitHost.GetRepo(ctx, q.RepoID)
	if e != nil {
		return q, nil, e
	}
	ws, e := r.o.Workspaces.Get(ctx, repo.WorkspaceID)
	if e != nil {
		return q, nil, e
	}
	q.WorkspaceID = ws.ID
	fetched, e := r.gitHost.FetchPRDiffAndMeta(ctx, caller, repo, q.PRNumber, services)
	if e != nil {
		return q, nil, e
	}
	q.DiffText, _ = RenderDiff(fetched.Diff, 200_000)
	q.UserContext = request.Context
	if request.IssueAccountID != nil && request.IssueKey != nil {
		jira, e := r.linkedIssue(ctx, caller, *request.IssueAccountID, *request.IssueKey, services)
		if e != nil {
			slog.Warn("failed to fetch Jira story; proceeding without context", "review", q.ReviewID, "error", e)
		} else {
			q.JiraContext = &jira
		}
	}
	var source, head *string
	if fetched.HasDetail {
		source = fetched.SourceBranch
		head = fetched.HeadSHA
		src, dst := "", ""
		if fetched.SourceBranch != nil {
			src = *fetched.SourceBranch
		}
		if fetched.TargetBranch != nil {
			dst = *fetched.TargetBranch
		}
		q.Branches = &Branches{Source: src, Dest: dst}
	} else if fetched.DetailErr != nil {
		slog.Warn("get_pr for branch names failed", "review", q.ReviewID, "error", fetched.DetailErr)
	}
	if ctx.Err() != nil {
		return q, nil, ctx.Err()
	}
	wt := r.gitHost.MaterializePRWorktreeForRepo(ctx, repo, r.o.TempDir, q.ReviewID, q.PRNumber, source, head, "", services)
	q.RepoPath = repo.Path
	if wt == nil {
		return q, nil, nil
	}
	q.RepoPath = wt.Path
	if q.Branches != nil {
		q.Branches.CheckedOut = true
	}
	release := func() {
		cleanup := context.WithoutCancel(r.ctx)
		r.gitHost.TeardownPRWorktreeForRepo(cleanup, repo.Path, *wt)
	}
	return q, release, nil
}
func (r *Runtime) linkedIssue(ctx context.Context, caller auth.Context, id, key string, services PRServices) (string, error) {
	account, e := services.Issues.GetAccount(ctx, id)
	if e != nil {
		return "", e
	}
	if e = auth.AuthorizeOwner(account, caller.EffectiveUser); e != nil {
		return "", e
	}
	token, ok, e := services.Secrets.Get(account.TokenRef)
	if e != nil {
		return "", e
	}
	if !ok {
		return "", core.Error{Kind: core.Invalid, Detail: "token missing for issue account " + account.ID}
	}
	detail, e := services.Clients.TrackerForAccount(account, token).GetIssue(ctx, key)
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("## Linked Jira story\n%s — %s [%s]\n\n%s\n\n---\n\n", detail.Key, detail.Summary, detail.Status, detail.Description), nil
}
