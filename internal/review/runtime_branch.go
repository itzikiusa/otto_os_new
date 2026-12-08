package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"otto/internal/core"
	"otto/internal/runwithottorepo"
	"otto/internal/usage/budget"
	"otto/internal/workspaces"
	"sync"
)

// BranchReviewRequest is a trusted internal launch request, never an HTTP body.
// FreezeForWorkflow follows source's checkpoint branch: freeze effective config,
// HEAD and diff identity before adoption/creation. Ordinary Run launches retain
// source's deferred config lookup when no override was supplied.
type BranchReviewRequest struct {
	RepoID, WorktreePath    string
	Base                    *string
	ConfigOverride          *Config
	JiraContext, RunContext *string
	ModeOverride            *Mode
	ForRun                  *string
	FreezeForWorkflow       bool
}
type BranchReviewSnapshot struct {
	Request          BranchReviewRequest
	Resolved         ResolvedBase
	Head, DiffSHA256 string
	DiffBytes        uint64
	NoChanges        bool
}
type BranchReviewLaunch struct {
	ReviewID  string
	Resolved  ResolvedBase
	NoChanges bool
	DiffBytes uint64
	// Done closes only after the accepted new worker's owned cleanup. It is
	// already closed for the source synchronous empty-diff completion.
	Done <-chan struct{}
}

// Preparation retains immutable input data, not a background worker/lease.
// Every IO phase separately admits to the shared Runtime, so abandoning a
// prepared value cannot keep daemon Close waiting for an uncalled Start.
type PreparedBranchReview struct {
	runtime    *Runtime
	request    BranchReviewRequest
	repo       RepoRef
	workspace  workspaces.Workspace
	resolved   ResolvedBase
	diff, head string
	mu         sync.Mutex
	createdID  string
	started    bool
}

func cloneBranchConfig(c Config) Config {
	cloneAgents := func(in []AgentConfig) []AgentConfig {
		if in == nil {
			return nil
		}
		out := append([]AgentConfig{}, in...)
		for i := range out {
			if in[i].Providers != nil {
				out[i].Providers = append([]string{}, in[i].Providers...)
			}
		}
		return out
	}
	c.Agents = cloneAgents(c.Agents)
	c.CustomPresets = cloneAgents(c.CustomPresets)
	if c.Summarizer.Providers != nil {
		c.Summarizer.Providers = append([]string{}, c.Summarizer.Providers...)
	}
	c.MaxAttempts = clonePointer(c.MaxAttempts)
	c.TimeoutSeconds = clonePointer(c.TimeoutSeconds)
	c.Mode = clonePointer(c.Mode)
	return c
}
func cloneBranchRequest(q BranchReviewRequest) BranchReviewRequest {
	q.Base = clonePointer(q.Base)
	q.JiraContext = clonePointer(q.JiraContext)
	q.RunContext = clonePointer(q.RunContext)
	q.ModeOverride = clonePointer(q.ModeOverride)
	q.ForRun = clonePointer(q.ForRun)
	if q.ConfigOverride != nil {
		c := cloneBranchConfig(*q.ConfigOverride)
		q.ConfigOverride = &c
	}
	return q
}
func (r *Runtime) preparedBranch(q BranchReviewRequest, repo RepoRef, ws workspaces.Workspace, resolved ResolvedBase, diff, head string) *PreparedBranchReview {
	return &PreparedBranchReview{runtime: r, request: cloneBranchRequest(q), repo: repo, workspace: ws, resolved: resolved, diff: diff, head: head}
}
func (r *Runtime) PrepareBranchReview(ctx context.Context, q BranchReviewRequest) (*PreparedBranchReview, error) {
	if x := r.admit(); x != nil {
		return nil, x
	}
	defer r.tasks.Done()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	ctx = owned
	q = cloneBranchRequest(q)
	repo, x := r.gitHost.GetRepo(ctx, q.RepoID)
	if x != nil {
		return nil, x
	}
	ws, x := r.o.Workspaces.Get(ctx, repo.WorkspaceID)
	if x != nil {
		return nil, x
	}
	resolved, x := r.gitHost.ResolveBase(ctx, q.WorktreePath, q.Base)
	if x != nil {
		return nil, x
	}
	diff, x := r.gitHost.ReviewDiffText(ctx, q.WorktreePath, resolved.DiffRef)
	if x != nil {
		return nil, x
	}
	head := ""
	if q.FreezeForWorkflow {
		if q.ConfigOverride == nil {
			config := r.LoadConfigForRepo(ctx, q.RepoID)
			q.ConfigOverride = &config
		}
		head, x = r.gitHost.RevParseHead(ctx, q.WorktreePath)
		if x != nil {
			return nil, x
		}
	}
	return r.preparedBranch(q, repo, ws, resolved, diff, head), nil
}
func (p *PreparedBranchReview) Snapshot() BranchReviewSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	hash := ""
	if p.request.FreezeForWorkflow {
		sum := sha256.Sum256([]byte(p.diff))
		hash = hex.EncodeToString(sum[:])
	}
	return BranchReviewSnapshot{Request: cloneBranchRequest(p.request), Resolved: p.resolved, Head: p.head, DiffSHA256: hash, DiffBytes: uint64(len(p.diff)), NoChanges: trim(p.diff) == ""}
}
func (p *PreparedBranchReview) Create(ctx context.Context, budgets *budget.Service) (Review, error) {
	r := p.runtime
	if x := r.admit(); x != nil {
		return Review{}, x
	}
	defer r.tasks.Done()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	ctx = owned
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.createdID != "" {
		return r.o.Reviews.GetReview(ctx, p.createdID)
	}
	if x := ReviewBudgetGate(ctx, p.repo.WorkspaceID, budgets); x != nil {
		return Review{}, x
	}
	row, x := r.o.Reviews.CreateReview(ctx, p.repo.ID, 0)
	if x != nil {
		return Review{}, x
	}
	p.createdID = row.ID
	return row, nil
}
func (p *PreparedBranchReview) associateRun(ctx context.Context, runs *runwithottorepo.Repository) error {
	r := p.runtime
	if x := r.admit(); x != nil {
		return x
	}
	defer r.tasks.Done()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	ctx = owned
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.request.ForRun == nil {
		return nil
	}
	if runs == nil || !runs.UsesStore(r.o.Reviews.store) {
		return core.Error{Kind: core.Invalid, Detail: "branch review requires the actual selected-state run repository"}
	}
	if p.createdID == "" || p.started {
		return core.Error{Kind: core.Invalid, Detail: "branch review association must precede start"}
	}
	id := p.createdID
	return runs.SetFields(ctx, *p.request.ForRun, runwithottorepo.Patch{ReviewID: &id})
}
func (p *PreparedBranchReview) Start(ctx context.Context) (BranchReviewLaunch, error) {
	r := p.runtime
	if x := r.admit(); x != nil {
		return BranchReviewLaunch{}, x
	}
	launched := false
	defer func() {
		if !launched {
			r.tasks.Done()
		}
	}()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	ctx = owned
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.createdID == "" {
		return BranchReviewLaunch{}, core.Error{Kind: core.Invalid, Detail: "branch review has not been created"}
	}
	if p.started {
		return BranchReviewLaunch{}, core.Error{Kind: core.Invalid, Detail: "branch review already started"}
	}
	if x := ctx.Err(); x != nil {
		return BranchReviewLaunch{}, x
	}
	id := p.createdID
	done := make(chan struct{})
	result := BranchReviewLaunch{ReviewID: id, Resolved: p.resolved, NoChanges: trim(p.diff) == "", DiffBytes: uint64(len(p.diff)), Done: done}
	if result.NoChanges {
		p.started = true
		x := r.transition(ctx, p.workspace.ID, id, ReviewDone, nil)
		close(done)
		return result, x
	}
	// The actual caller has durably associated its child before this announce.
	r.emit(p.workspace.ID, id, nil, string(ReviewRunning))
	source, x := r.gitHost.CurrentBranch(ctx, p.request.WorktreePath)
	var branches *Branches
	if x == nil && source != "" {
		branches = &Branches{Source: source, Dest: p.resolved.Branch, CheckedOut: true}
	}
	if x := ctx.Err(); x != nil {
		return BranchReviewLaunch{}, x
	}
	q := cloneBranchRequest(p.request)
	request := RunReviewRequest{ReviewID: id, RepoID: p.repo.ID, WorkspaceID: p.workspace.ID, RepoPath: q.WorktreePath, DiffText: p.diff, PRNumber: 0, Branches: branches, ConfigOverride: q.ConfigOverride, JiraContext: q.JiraContext, UserContext: q.RunContext, ModeOverride: q.ModeOverride}
	attempt, release := r.registerAttempt(r.ctx, id)
	p.started = true
	launched = true
	go func() {
		defer close(done)
		defer r.tasks.Done()
		defer release()
		defer func() {
			if v := recover(); v != nil {
				slog.Warn("branch review task panicked", "review", id, "panic", v)
			}
		}()
		if x := r.runAttempt(request, attempt, nil); x != nil {
			slog.Warn("branch review failed", "review", id, "error", x)
		}
	}()
	return result, nil
}

// LaunchBranchReview is source branch_sized for Run with Otto. The concrete
// selected-state DAO association occurs before any announce or background spawn;
// a failed association returns the source error and leaves its created row.
func (r *Runtime) LaunchBranchReview(ctx context.Context, q BranchReviewRequest, budgets *budget.Service, runs *runwithottorepo.Repository) (BranchReviewLaunch, error) {
	prepared, x := r.PrepareBranchReview(ctx, q)
	if x != nil {
		return BranchReviewLaunch{}, x
	}
	if _, x = prepared.Create(ctx, budgets); x != nil {
		return BranchReviewLaunch{}, x
	}
	if x = prepared.associateRun(ctx, runs); x != nil {
		return BranchReviewLaunch{}, x
	}
	return prepared.Start(ctx)
}

// AssociationFailed preserves source workflow checkpoint-write failure status
// and event. Workflow owns its actual checkpoint DAO and original error.
func (p *PreparedBranchReview) AssociationFailed(ctx context.Context) error {
	r := p.runtime
	if x := r.admit(); x != nil {
		return x
	}
	defer r.tasks.Done()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	ctx = owned
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.createdID == "" || p.started {
		return core.Error{Kind: core.Invalid, Detail: "branch review association failure must precede start"}
	}
	p.started = true
	note := "workflow association could not be saved"
	return r.transition(ctx, p.workspace.ID, p.createdID, ReviewError, &note)
}
func ReviewAdoptable(row Review) bool {
	if row.Status == ReviewRunning {
		return true
	}
	fallback := row.SummaryFallback != nil && *row.SummaryFallback
	return row.Status == ReviewDone && RunComplete(row.Agents, fallback)
}

// WaitForReview joins the registered accepted attempts for this review, including
// branch launches registered synchronously before Start returns. Durable adopted
// rows without an in-process worker have no local cleanup to join.
func (r *Runtime) WaitForReview(ctx context.Context, id string) error {
	for {
		r.mu.Lock()
		wait := make([]<-chan struct{}, 0, len(r.attempts[id]))
		for a := range r.attempts[id] {
			wait = append(wait, a.done)
		}
		r.mu.Unlock()
		if len(wait) == 0 {
			return nil
		}
		for _, done := range wait {
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}
