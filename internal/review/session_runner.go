package review

import (
	"context"
	"log/slog"
	"os"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"sync"
	"time"
)

type SharedStates struct {
	mu   sync.Mutex
	rows []AgentState
}

func cloneAgentState(a AgentState) AgentState {
	a.SessionID = clonePointer(a.SessionID)
	a.LensSlugs = append([]string{}, a.LensSlugs...)
	fs := make([]Finding, len(a.Findings))
	for i, f := range a.Findings {
		fs[i] = cloneFinding(f)
	}
	a.Findings = fs
	return a
}
func NewSharedStates(rows []AgentState) *SharedStates {
	s := &SharedStates{rows: make([]AgentState, len(rows))}
	for i, a := range rows {
		s.rows[i] = cloneAgentState(a)
	}
	return s
}
func (s *SharedStates) Snapshot() []AgentState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AgentState, len(s.rows))
	for i, a := range s.rows {
		out[i] = cloneAgentState(a)
	}
	return out
}
func (s *SharedStates) update(index uint64, change func(*AgentState)) *AgentState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index >= uint64(len(s.rows)) {
		return nil
	}
	change(&s.rows[int(index)])
	row := cloneAgentState(s.rows[int(index)])
	return &row
}

type SessionRunnerOptions struct {
	Manager  *sessionmanager.Manager
	Runs     *agentrun.Service
	Reviews  *Repository
	Registry *meta.Registry
	TempDir  string
}
type SessionRunner struct{ o SessionRunnerOptions }

func NewSessionRunner(o SessionRunnerOptions) (*SessionRunner, error) {
	if o.Manager == nil || o.Runs == nil || o.Reviews == nil || o.Registry == nil || o.TempDir == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: "review sessions require manager, shared runner, reviews, registry and captured temp directory"}
	}
	return &SessionRunner{o: o}, nil
}

type SessionRunRequest struct {
	Workspace                              workspaces.Workspace
	User                                   identity.User
	Provider, Model, CWD, ReviewID, Prompt string
	AgentIndex, TimeoutSeconds             uint64
	MaxAttempts                            *uint32
	SkillsAddDir                           *string
	LensSlugs                              []string
	States                                 *SharedStates
}
type AgentRunResult struct {
	Findings []Finding
	Errored  bool
}

func (s *SessionRunner) persist(ctx context.Context, r SessionRunRequest, change func(*AgentState)) {
	if row := r.States.update(r.AgentIndex, change); row != nil {
		_ = s.o.Reviews.SetAgentAt(ctx, r.ReviewID, r.AgentIndex, *row)
	}
}
func (s *SessionRunner) runOnce(ctx context.Context, r SessionRunRequest) agentrun.RunOutcome {
	path := FindingsPathIn(s.o.TempDir, r.ReviewID, r.AgentIndex)
	_ = os.Remove(path)
	RemoveLensFindingsFilesIn(s.o.TempDir, r.ReviewID, r.AgentIndex)
	m := ReviewSessionMeta(r.ReviewID, r.AgentIndex, len(r.LensSlugs) > 0)
	if dirs := ReviewSkillsExtraDirs(r.Provider, r.SkillsAddDir); dirs != nil {
		m.Set("extra_dirs", dirs)
	}
	if model := trim(r.Model); model != "" {
		m.Set("model", model)
	}
	raw, e := orderedjson.Marshal(m)
	if e != nil {
		return agentrun.RunOutcome{Reason: agentrun.CreateFailed}
	}
	provider, cwd := r.Provider, r.CWD
	row, e := s.o.Manager.Create(ctx, r.Workspace, r.User.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, CWD: &cwd, Meta: raw}, nil)
	if e != nil {
		slog.Warn("review session creation failed", "provider", r.Provider, "error", e)
		return agentrun.RunOutcome{Reason: agentrun.CreateFailed}
	}
	sid := row.ID
	s.persist(context.WithoutCancel(ctx), r, func(a *AgentState) { a.Status = "running"; a.SessionID = &sid; a.Note = "" })
	if !s.o.Manager.SubmitPrompt(ctx, sid, AugmentPrompt(r.Prompt, path)) {
		return agentrun.RunOutcome{SessionID: &sid, Reason: agentrun.Exited}
	}
	files := make([]agentrun.LensFile, len(r.LensSlugs))
	for i, slug := range r.LensSlugs {
		files[i] = agentrun.LensFile{Slug: slug, Path: LensFindingsPathIn(s.o.TempDir, r.ReviewID, r.AgentIndex, slug)}
	}
	valid := func(text string) bool { _, ok := ParseFindingsArray(text); return ok }
	seconds := r.TimeoutSeconds
	return s.o.Runs.WatchForResult(ctx, agentrun.WatchRequest{SessionID: sid, Provider: r.Provider, ProviderSessionID: row.ProviderSessionID, CWD: r.CWD, OutPath: path, TimeoutSeconds: &seconds, WaitingIdle: 120 * time.Second, StuckIdle: 900 * time.Second, TranscriptOK: valid, Guard: agentrun.WatchGuard{PendingAware: true, ResultOK: valid, LensFiles: files}, OnStatus: func(status agentrun.WatchStatus) {
		s.persist(context.WithoutCancel(ctx), r, func(a *AgentState) {
			if status == agentrun.WatchWaiting {
				a.Status = "waiting"
				a.Note = "looks blocked on input — Open it to respond"
			} else {
				a.Status = "running"
				a.Note = ""
			}
		})
	}, OnNote: func(note string) { s.persist(context.WithoutCancel(ctx), r, func(a *AgentState) { a.Note = note }) }})
}

// Run uses real manager creation/submission and the shared source watcher and
// recovery loop. Its caller owns admission and joins this invocation before DB
// shutdown; this leaf never detaches startup or invents completion.
func (s *SessionRunner) Run(ctx context.Context, r SessionRunRequest) AgentRunResult {
	if r.States == nil {
		return AgentRunResult{Findings: []Finding{}, Errored: true}
	}
	r.LensSlugs = append([]string{}, r.LensSlugs...)
	r.MaxAttempts = clonePointer(r.MaxAttempts)
	r.SkillsAddDir = clonePointer(r.SkillsAddDir)
	outcome := s.o.Runs.RunWithRecovery(ctx, EffectiveMaxAttempts(r.MaxAttempts), []time.Duration{3 * time.Second}, func(context.Context) bool { return LensCoveredBy(r.States.Snapshot(), r.AgentIndex) != nil }, func(ctx context.Context, _ uint32) agentrun.RunOutcome { return s.runOnce(ctx, r) })
	cleanup := context.WithoutCancel(ctx)
	if outcome.Raw != nil {
		findings := ParseFindings(*outcome.Raw)
		missing := []string{}
		if len(r.LensSlugs) > 0 {
			files := make([]agentrun.LensFile, len(r.LensSlugs))
			for i, slug := range r.LensSlugs {
				files[i] = agentrun.LensFile{Slug: slug, Path: LensFindingsPathIn(s.o.TempDir, r.ReviewID, r.AgentIndex, slug)}
			}
			missing = MergeLensFiles(&findings, files)
		}
		s.persist(cleanup, r, func(a *AgentState) {
			a.Status = "done"
			a.Note = PartialOrCountNote(uint64(len(findings)), missing)
			a.CommentCount = uint32(len(findings))
			a.Findings = make([]Finding, len(findings))
			for i, f := range findings {
				a.Findings[i] = cloneFinding(f)
			}
		})
		return AgentRunResult{Findings: findings}
	}
	if outcome.Reason == agentrun.Superseded {
		by := ""
		if p := LensCoveredBy(r.States.Snapshot(), r.AgentIndex); p != nil {
			by = *p
		}
		s.persist(cleanup, r, func(a *AgentState) { a.Status = "skipped"; a.Note = "skipped — " + by + " already covered this lens" })
	} else {
		s.persist(cleanup, r, func(a *AgentState) { a.Status = "error"; a.Note = ReviewErrorNote(outcome.Reason) })
	}
	return AgentRunResult{Findings: []Finding{}, Errored: true}
}
func (s *SessionRunner) StopSessions(ctx context.Context, ids []string) {
	for _, id := range ids {
		row, e := s.o.Manager.Get(ctx, id)
		if e != nil {
			continue
		}
		if row.Status == sessionmodel.Exited || row.Status == sessionmodel.Reconnectable {
			continue
		}
		if s.o.Registry.SupportsResume(row.Provider) {
			e = s.o.Manager.Suspend(ctx, id)
		} else {
			e = s.o.Manager.KillSession(ctx, id)
		}
		if e != nil {
			slog.Warn("review session teardown failed", "session", id, "error", e)
		}
	}
}
