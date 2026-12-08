package review

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/usage/budget"
	"strings"
	"time"
	"unicode/utf8"
)

func safeReviewComponent(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\\x00")
}

// RetryAgent atomically claims only a settled row. The setup claim is restored
// synchronously on every rejected/canceled setup; after return the runtime owns
// the queued worker and its cancellation registration through final cleanup.
func (r *Runtime) RetryAgent(ctx context.Context, caller auth.Context, id string, index uint64, budgets *budget.Service, services PRServices) (Review, error) {
	if e := r.admit(); e != nil {
		return Review{}, e
	}
	launched := false
	defer func() {
		if !launched {
			r.tasks.Done()
		}
	}()
	if !safeReviewComponent(id) {
		return Review{}, core.Error{Kind: core.NotFound, Detail: "review"}
	}
	setup, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	review, e := r.o.Reviews.GetReview(setup, id)
	if e != nil {
		return Review{}, e
	}
	repo, e := r.gitHost.GetRepo(setup, review.RepoID)
	if e != nil {
		return Review{}, e
	}
	ws, e := r.o.Workspaces.Get(setup, repo.WorkspaceID)
	if e != nil {
		return Review{}, e
	}
	if index >= uint64(len(review.Agents)) {
		return Review{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("no review agent at index %d", index)}
	}
	if why := AgentRetryBlock(review.Status, index, review.Agents[index].Status); why != nil {
		return Review{}, core.Error{Kind: core.Conflict, Detail: *why}
	}
	if e = ReviewBudgetGate(setup, repo.WorkspaceID, budgets); e != nil {
		return Review{}, e
	}
	prompt, e := r.o.Reviews.GetAgentPrompt(setup, id, index)
	if e != nil || prompt == nil {
		raw, e := os.ReadFile(PromptPathIn(r.o.TempDir, id, index))
		if e != nil || !utf8.Valid(raw) {
			return Review{}, core.Error{Kind: core.Invalid, Detail: "cannot retry: this agent's prompt is no longer available — re-run the review"}
		}
		p := string(raw)
		prompt = &p
	}
	users, e := r.o.Users.List(setup)
	if e != nil {
		return Review{}, core.Error{Kind: core.Internal, Detail: "no root user"}
	}
	rootIndex := -1
	for i, user := range users {
		if user.IsRoot {
			rootIndex = i
			break
		}
	}
	if rootIndex < 0 {
		return Review{}, core.Error{Kind: core.Internal, Detail: "no root user"}
	}
	settled := review.Agents[index]
	pending := cloneAgentState(settled)
	pending.Status = "pending"
	pending.Note = "retrying…"
	pending.SessionID = nil
	pending.Findings = []Finding{}
	pending.CommentCount = 0
	claimed, e := r.o.Reviews.ClaimAgentRetry(setup, id, index, pending)
	if e != nil {
		return Review{}, e
	}
	if !claimed {
		return Review{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("agent %d is already being retried", index)}
	}
	defer func() {
		if !launched {
			_ = r.o.Reviews.SetAgentAt(context.WithoutCancel(setup), id, index, settled)
		}
	}()
	if settled.SessionID != nil {
		_, _ = r.o.Manager.Archive(setup, *settled.SessionID)
	}
	a, release := r.registerAttempt(r.ctx, id)
	agentCtx, agentCancel := context.WithCancel(a.ctx)
	r.mu.Lock()
	a.agents[index] = agentCancel
	r.mu.Unlock()
	defer func() {
		if !launched {
			release()
		}
	}()
	diffPath := r.diffPath(id)
	var diffLen int
	if info, e := os.Stat(diffPath); e == nil {
		diffLen = int(info.Size())
	}
	if diffLen == 0 {
		diff, e := r.o.Reviews.GetDiff(setup, id)
		if e != nil {
			return Review{}, core.Error{Kind: core.Internal, Detail: "Couldn't write the diff for the reviewers: " + e.Error()}
		}
		if diff == nil {
			return Review{}, core.Error{Kind: core.Conflict, Detail: "this review has no stored diff to retry against; start a new review"}
		}
		if e = os.WriteFile(diffPath, []byte(*diff), 0666); e != nil {
			return Review{}, core.Error{Kind: core.Internal, Detail: "Couldn't write the diff for the reviewers: " + e.Error()}
		}
		diffLen = len(*diff)
	}
	skills := r.stageSkills()
	if e = setup.Err(); e != nil {
		return Review{}, e
	}
	review.Agents[index] = pending
	states := NewSharedStates(review.Agents)
	timeout := ReviewAgentTimeoutSeconds(diffLen, nil)
	launched = true
	a.afterRelease = func() { r.sweepRetryIfIdle(id) }
	go func() {
		defer r.tasks.Done()
		defer func() {
			release()
			if p := recover(); p != nil {
				slog.Warn("review retry panicked", "review", id, "panic", p)
			}
		}()
		fail := func(err error) {
			row := states.Snapshot()[index]
			row.Status = "error"
			row.Note = err.Error()
			_ = r.o.Reviews.SetAgentAt(context.WithoutCancel(agentCtx), id, index, row)
		}
		permit, e := r.o.Pool.Acquire(agentCtx)
		if e != nil {
			fail(fmt.Errorf("stopped by user"))
			return
		}
		defer permit()
		suffix := fmt.Sprintf("-a%d-%d", index, time.Now().UnixMilli())
		wt, e := r.retryCheckout(agentCtx, repo, id, review.PRNumber, suffix, services)
		if e != nil {
			fail(e)
			return
		}
		defer r.releaseRetryCheckout(repo, wt)
		cwd := repo.Path
		if wt != nil {
			cwd = wt.Path
		}
		r.sessionRunner().Run(agentCtx, SessionRunRequest{Workspace: ws, User: users[rootIndex], Provider: settled.Provider, Model: settled.Model, CWD: cwd, ReviewID: id, AgentIndex: index, Prompt: *prompt, TimeoutSeconds: timeout, SkillsAddDir: skills, LensSlugs: settled.LensSlugs, States: states})
	}()
	return r.o.Reviews.GetReview(setup, id)
}
func (r *Runtime) diffPath(id string) string { return r.o.TempDir + "/otto-review-" + id + ".diff" }
func (r *Runtime) sweepRetryIfIdle(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for a := range r.attempts[id] {
		if len(a.agents) > 0 {
			return
		}
	}
	r.removeTemp(id)
}
