package review

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/transcript"
	"strings"
	"sync"
	"time"
)

const ReviewSpawnStagger = 1500 * time.Millisecond

type RunReviewRequest struct {
	ReviewID, RepoID, WorkspaceID, RepoPath, DiffText string
	PRNumber                                          uint64
	JiraContext, UserContext                          *string
	Branches                                          *Branches
	ConfigOverride                                    *Config
	ModeOverride                                      *Mode
	ResolveSkip                                       *string
}
type runtimeAttempt struct {
	done         chan struct{}
	afterRelease func()
	ctx          context.Context
	cancel       context.CancelFunc
	agents       map[uint64]context.CancelFunc
}
type Runtime struct {
	o         RuntimeOptions
	gitHost   ReviewGitHost
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	tasks     sync.WaitGroup
	closeDone chan struct{}
	attempts  map[string]map[*runtimeAttempt]bool
	// Private barrier for accepted-write ownership tests; nil in production.
	beforePrompt       func(uint64)
	beforePRPrepare    func()
	beforeSummaryRetry func()
	beforeLearning     func()
	beforeCommentPost  func()
}

func NewRuntime(ctx context.Context, o RuntimeOptions) (*Runtime, error) {
	if ctx == nil || o.Reviews == nil || o.Users == nil || o.Workspaces == nil || !o.hasGitHost() || o.Manager == nil || o.Runs == nil || o.Registry == nil || o.Resolver == nil || o.Library == nil || o.Trust == nil || o.Settings == nil || o.Events == nil || o.Findings == nil || o.FindingEvents == nil || o.Proof == nil || o.Feedback == nil || o.TempDir == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: "review runtime requires actual repositories, manager, runner, providers, trust, events, findings, proof, feedback and captured temp directory"}
	}
	if o.Pool == nil {
		o.Pool = ReviewerSlots()
	}
	lifetime, cancel := context.WithCancel(ctx)
	r := &Runtime{o: o, ctx: lifetime, cancel: cancel, attempts: map[string]map[*runtimeAttempt]bool{}}
	r.gitHost = r.o.resolveGitHost()
	return r, nil
}
func (r *Runtime) admit() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("review runtime closed")
	}
	r.tasks.Add(1)
	return nil
}
func (r *Runtime) Close(ctx context.Context) error {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		r.cancel()
		r.closeDone = make(chan struct{})
		go func() { r.tasks.Wait(); close(r.closeDone) }()
	}
	done := r.closeDone
	r.mu.Unlock()
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (r *Runtime) agentRegistered(id string, index uint64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for a := range r.attempts[id] {
		if _, ok := a.agents[index]; ok {
			return true
		}
	}
	return false
}
func (r *Runtime) cancelled(ctx context.Context, id string) bool {
	if ctx.Err() != nil {
		return true
	}
	status, e := r.o.Reviews.ReviewStatus(ctx, id)
	return e == nil && status == ReviewCancelled
}
func (r *Runtime) signal(id string, index *uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for a := range r.attempts[id] {
		if index == nil {
			a.cancel()
		} else if cancel := a.agents[*index]; cancel != nil {
			cancel()
		}
	}
}
func (r *Runtime) emit(workspace, id string, sid *string, status string) {
	r.o.Events.Publish(events.ReviewChanged{WorkspaceID: workspace, ReviewID: id, SessionID: sid, Status: status})
}
func (r *Runtime) transition(ctx context.Context, workspace, id string, status ReviewStatus, note *string) error {
	e := r.o.Reviews.SetStatus(ctx, id, status, note)
	if e != nil {
		slog.Error("set review status failed", "review", id, "status", status, "error", e)
	}
	r.emit(workspace, id, nil, string(status))
	return e
}
func (r *Runtime) sessionRunner() *SessionRunner {
	s, _ := NewSessionRunner(SessionRunnerOptions{Manager: r.o.Manager, Runs: r.o.Runs, Reviews: r.o.Reviews, Registry: r.o.Registry, TempDir: r.o.TempDir})
	return s
}
func (r *Runtime) stopReview(ctx context.Context, id string) {
	if row, e := r.o.Reviews.GetReview(ctx, id); e == nil {
		ids := []string{}
		for _, a := range row.Agents {
			if a.SessionID != nil {
				ids = append(ids, *a.SessionID)
			}
		}
		r.sessionRunner().StopSessions(ctx, ids)
	}
}
func (r *Runtime) removeTemp(id string) {
	entries, e := os.ReadDir(r.o.TempDir)
	if e != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "otto-review-"+id) {
			if info, e := entry.Info(); e == nil && info.Mode().IsRegular() {
				_ = os.Remove(transcript.JoinPath(r.o.TempDir, entry.Name()))
			}
		}
	}
}
func (r *Runtime) Cancel(ctx context.Context, id string) error {
	if e := r.admit(); e != nil {
		return e
	}
	defer r.tasks.Done()
	row, e := r.o.Reviews.GetReview(ctx, id)
	if e != nil {
		return e
	}
	repo, e := r.gitHost.GetRepo(ctx, row.RepoID)
	if e != nil {
		return e
	}
	if row.Status != ReviewRunning {
		return nil
	}
	r.signal(id, nil)
	// Whole-review Cancel is a kill, unlike completed-run retirement which
	// preserves resumable reviewers. Source lifecycle.rs intentionally differs.
	for _, agent := range row.Agents {
		if agent.SessionID != nil {
			_ = r.o.Manager.KillSession(context.WithoutCancel(ctx), *agent.SessionID)
		}
	}
	r.removeTemp(id)
	_ = r.o.Reviews.DeleteRunArtifacts(ctx, id)
	return r.transition(ctx, repo.WorkspaceID, id, ReviewCancelled, nil)
}

// RunReview owns every accepted reviewer and summarizer until cleanup has joined.
// The host cancels/closes this runtime before shared runs, manager, or Store.
func (r *Runtime) RunReview(ctx context.Context, q RunReviewRequest) (err error) {
	if e := r.admit(); e != nil {
		return e
	}
	defer r.tasks.Done()
	return r.runReviewAccepted(ctx, q)
}
func (r *Runtime) registerAttempt(ctx context.Context, id string) (*runtimeAttempt, func()) {
	runCtx, cancel := context.WithCancel(r.ctx)
	stop := context.AfterFunc(ctx, cancel)
	a := &runtimeAttempt{done: make(chan struct{}), ctx: runCtx, cancel: cancel, agents: map[uint64]context.CancelFunc{}}
	r.mu.Lock()
	if r.attempts[id] == nil {
		r.attempts[id] = map[*runtimeAttempt]bool{}
	}
	r.attempts[id][a] = true
	r.mu.Unlock()
	var once sync.Once
	return a, func() {
		once.Do(func() {
			defer func() {
				r.mu.Lock()
				delete(r.attempts[id], a)
				if len(r.attempts[id]) == 0 {
					delete(r.attempts, id)
				}
				r.mu.Unlock()
				close(a.done)
			}()
			stop()
			cancel()
			// Retirement no longer counts as a live agent, but stays joinable until
			// its final source cleanup (including retry artifact sweeping) is done.
			r.mu.Lock()
			a.agents = nil
			r.mu.Unlock()
			if a.afterRelease != nil {
				a.afterRelease()
			}
		})
	}
}
func (r *Runtime) runReviewAccepted(ctx context.Context, q RunReviewRequest) error {
	a, release := r.registerAttempt(ctx, q.ReviewID)
	defer release()
	return r.runAttempt(q, a, nil)
}

type reviewPreparation func(context.Context, RunReviewRequest) (RunReviewRequest, func(), error)

func (r *Runtime) runAttempt(q RunReviewRequest, a *runtimeAttempt, prepare reviewPreparation) (err error) {
	runCtx := a.ctx
	if r.cancelled(runCtx, q.ReviewID) {
		return nil
	}
	var releasePrepared func()
	cleanup := context.WithoutCancel(runCtx)
	defer func() {
		p := recover()
		r.stopReview(cleanup, q.ReviewID)
		if releasePrepared != nil {
			releasePrepared()
		}
		r.removeTemp(q.ReviewID)
		// Cancel's endpoint sweep may precede an already accepted staggered
		// prompt writer. The joined owner repeats durable cleanup only for a
		// committed user cancellation; shutdown still retains retry artifacts.
		if status, e := r.o.Reviews.ReviewStatus(cleanup, q.ReviewID); e == nil && status == ReviewCancelled {
			_ = r.o.Reviews.DeleteRunArtifacts(cleanup, q.ReviewID)
		}
		if p != nil {
			panic(p)
		}
		if r.cancelled(runCtx, q.ReviewID) {
			return
		}
		if err != nil {
			msg := err.Error()
			_ = r.transition(cleanup, q.WorkspaceID, q.ReviewID, ReviewError, &msg)
		} else {
			_ = r.transition(cleanup, q.WorkspaceID, q.ReviewID, ReviewDone, nil)
		}
	}()
	if prepare != nil {
		var e error
		q, releasePrepared, e = prepare(runCtx, q)
		if e != nil {
			return e
		}
		if r.cancelled(runCtx, q.ReviewID) {
			return nil
		}
	}
	return r.runCore(runCtx, q, a)
}
func (r *Runtime) runCore(ctx context.Context, q RunReviewRequest, a *runtimeAttempt) error {
	ws, e := r.o.Workspaces.Get(ctx, q.WorkspaceID)
	if e != nil {
		return e
	}
	cfg := r.LoadConfigForRepo(ctx, q.RepoID)
	if q.ConfigOverride != nil {
		cfg = *q.ConfigOverride
	}
	mode, _ := ModeSource(cfg)
	if q.ModeOverride != nil {
		mode = *q.ModeOverride
	}
	runs := ExpandAgentRuns(cfg, mode, r.o.Library, r.o.Home)
	rows := make([]AgentState, 0, len(runs)+1)
	for _, run := range runs {
		rows = append(rows, AgentState{Name: run.DisplayName, Provider: run.Provider, Model: run.Model, Status: "pending", Findings: []Finding{}, Lens: run.Lens, LensSlugs: run.LensSlugs()})
	}
	rows = append(rows, AgentState{Name: cfg.Summarizer.Name, Provider: cfg.Summarizer.Provider, Model: cfg.Summarizer.Model, Status: "pending", Findings: []Finding{}, LensSlugs: []string{}})
	if e = r.o.Reviews.SetAgents(ctx, q.ReviewID, rows); e != nil {
		return e
	}
	users, e := r.o.Users.List(ctx)
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: "no root user to run review agents"}
	}
	var root *identity.User
	for _, u := range users {
		if u.IsRoot {
			v := u
			root = &v
			break
		}
	}
	if root == nil {
		return core.Error{Kind: core.Internal, Detail: "no root user to run review agents"}
	}
	seconds := ReviewAgentTimeoutSeconds(len(q.DiffText), cfg.TimeoutSeconds)
	if mode == Orchestrator {
		seconds = OrchestratorBudgetSeconds(seconds, len(cfg.Agents))
	}
	trusted := map[string]bool{}
	for _, provider := range appendProviders(runs, "claude") {
		if !trusted[provider] {
			trusted[provider] = true
			r.o.Trust.Ensure(provider, q.RepoPath)
		}
	}
	diffPath := transcript.JoinPath(r.o.TempDir, "otto-review-"+q.ReviewID+".diff")
	if e = os.WriteFile(diffPath, []byte(q.DiffText), 0666); e != nil {
		return core.Error{Kind: core.Internal, Detail: "Couldn't write the diff for the reviewers: " + e.Error()}
	}
	_ = r.o.Reviews.SetDiff(ctx, q.ReviewID, q.DiffText)
	head, e := r.gitHost.RevParseHead(ctx, q.RepoPath)
	var headPtr *string
	if e == nil && head != "" {
		headPtr = &head
	}
	var branch *string
	if q.Branches != nil && q.Branches.Source != "" {
		branch = &q.Branches.Source
	}
	_ = r.o.Reviews.SetRunContext(ctx, q.ReviewID, RunContext{SourceBranch: branch, Cwd: &q.RepoPath, HeadSHA: headPtr})
	states := NewSharedStates(rows)
	bundle := r.stageSkills()
	files, lines := diffScale(q.DiffText)
	children := make([]context.Context, len(runs))
	r.mu.Lock()
	for i := range runs {
		child, cancel := context.WithCancel(ctx)
		children[i] = child
		a.agents[uint64(i)] = cancel
	}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		for _, cancel := range a.agents {
			cancel()
		}
		a.agents = map[uint64]context.CancelFunc{}
		r.mu.Unlock()
	}()
	findings := make([][]Finding, len(runs))
	var joined sync.WaitGroup
	for i, run := range runs {
		if i > 0 && ctx.Err() == nil {
			timer := time.NewTimer(ReviewSpawnStagger)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					<-timer.C
				}
			case <-timer.C:
			}
		}
		if r.beforePrompt != nil {
			r.beforePrompt(uint64(i))
		}
		lens := run.PromptLens
		if len(run.Lenses) > 0 {
			index := uint64(i)
			lens = ComposeOrchestratorPrompt(run.Lenses, run.Provider, func(slug string) string { return LensFindingsPathIn(r.o.TempDir, q.ReviewID, index, slug) }, FindingsPathIn(r.o.TempDir, q.ReviewID, index))
		}
		prompt := RuntimeReviewerPrompt(branchContext(q.Branches), files, lines, lens, guidance(q.UserContext), optionalText(q.JiraContext), diffPath)
		_ = os.WriteFile(PromptPathIn(r.o.TempDir, q.ReviewID, uint64(i)), []byte(prompt), 0666)
		_ = r.o.Reviews.SetAgentPrompt(context.WithoutCancel(ctx), q.ReviewID, uint64(i), prompt)
		joined.Add(1)
		go func(i int, run AgentRun, prompt string) {
			defer joined.Done()
			defer func() {
				if p := recover(); p != nil {
					slog.Warn("review worker panicked", "review", q.ReviewID, "agent", i, "panic", p)
				}
			}()
			release, e := r.o.Pool.Acquire(children[i])
			if e != nil {
				states.update(uint64(i), func(a *AgentState) { a.Status = "error"; a.Note = "stopped by user" })
				if row := states.Snapshot(); i < len(row) {
					_ = r.o.Reviews.SetAgentAt(context.WithoutCancel(ctx), q.ReviewID, uint64(i), row[i])
				}
				return
			}
			defer release()
			result := r.sessionRunner().Run(children[i], SessionRunRequest{Workspace: ws, User: *root, Provider: run.Provider, Model: run.Model, CWD: q.RepoPath, ReviewID: q.ReviewID, Prompt: prompt, AgentIndex: uint64(i), TimeoutSeconds: seconds, MaxAttempts: cfg.MaxAttempts, SkillsAddDir: bundle, LensSlugs: run.LensSlugs(), States: states})
			if !result.Errored {
				findings[i] = result.Findings
			}
		}(i, run, prompt)
	}
	joined.Wait()
	r.mu.Lock()
	for _, cancel := range a.agents {
		cancel()
	}
	a.agents = map[uint64]context.CancelFunc{}
	r.mu.Unlock()
	if r.cancelled(ctx, q.ReviewID) {
		return nil
	}
	return r.summarizeAndPersist(ctx, q, ws, *root, cfg.Summarizer, findings)
}
func appendProviders(runs []AgentRun, last string) []string {
	out := make([]string, 0, len(runs)+1)
	for _, run := range runs {
		out = append(out, run.Provider)
	}
	return append(out, last)
}
func optionalText(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func guidance(p *string) string {
	if p == nil || trim(*p) == "" {
		return ""
	}
	return "## Reviewer guidance\n" + trim(*p) + "\n\n---\n\n"
}
func branchContext(b *Branches) string {
	if b == nil || b.Source == "" {
		return ""
	}
	target := ""
	if b.Dest != "" {
		target = " targeting `" + b.Dest + "`"
	}
	if b.CheckedOut {
		return fmt.Sprintf("These changes are from branch `%s`%s. You are running inside a checkout of that source branch's latest code — the ACTUAL files are on disk around you; open and read them to verify your findings.\n\n", b.Source, target)
	}
	return fmt.Sprintf("These changes are from branch `%s`%s. That branch could NOT be checked out: the files on disk around you are a DIFFERENT revision, not the code under review. Judge the change from the diff itself; do not treat a file on disk that disagrees with the diff as evidence.\n\n", b.Source, target)
}
func diffScale(diff string) (files, lines int) {
	for _, line := range sourceLines(diff) {
		if strings.HasPrefix(line, "+++ b/") {
			files++
		}
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			lines++
		}
	}
	if files < 1 {
		files = 1
	}
	return
}
