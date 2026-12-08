package agentrun

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const TurnTimeout = 10 * time.Hour
const StuckIdle = 10 * time.Hour
const turnPoll = time.Second

type TurnRequest struct {
	ExistingSessionID            *string
	Title, CWD, Provider, Prompt string
	Meta                         json.RawMessage
	StuckAfter                   time.Duration
	OnReady                      func(string)
	OnRetirement                 func(*sessionmanager.SessionRetirement)
	OnStartupAttempt             func()
	captureRetirement            bool
}
type TurnResult struct{ Reply, SessionID string }
type TurnOptions struct {
	DoneFile                                *string
	DoneFileValidator                       func(string) bool
	TranscriptFallback, KillOnStall, Oracle bool
	// QuietDone is source compatibility metadata; silence never completes a turn.
	QuietDone  *time.Duration
	OnPhase    func(Phase)
	OnComplete func(CompleteVia)
	// OwnedCancelCause lets a joined caller retire captured process generations
	// itself for one explicit cancellation reason.
	OwnedCancelCause error
	// Assist abandonment drops observation; it is not the manual Stop signal.
	dropOnCancel bool
	// Preview scratch ownership requires this turn's worker to finish even
	// after its absolute deadline. Ordinary/manual turns keep source deadlines.
	joinOnDeadline bool
	retireOnError  bool
	original       *sessionmanager.SessionRetirement
}
type Service struct {
	options         ServiceOptions
	manager         *sessionmanager.Manager
	absoluteTimeout time.Duration // private deterministic deadline seam; zero uses source TurnTimeout
	turns           sync.WaitGroup
	turnMu          sync.Mutex
	closed          bool
	closeDone       chan struct{}
}

func NewService(manager *sessionmanager.Manager) *Service {
	return NewServiceWithOptions(manager, ServiceOptions{})
}

// Close fences new turns and joins owned startup/cleanup workers. The host
// cancels its admitted operations first; a Close deadline never claims that a
// still-running startup was joined. Later Close calls share the same join.
func (s *Service) Close(ctx context.Context) error {
	s.turnMu.Lock()
	if !s.closed {
		s.closed = true
		s.closeDone = make(chan struct{})
		go func() { s.turns.Wait(); close(s.closeDone) }()
	}
	done := s.closeDone
	s.turnMu.Unlock()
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

func (s *Service) RunSessionTurn(ctx context.Context, ws workspaces.Workspace, user identity.User, req TurnRequest) (TurnResult, error) {
	return s.runChatTurn(ctx, ws, user, req, false)
}
func (s *Service) runChatTurn(ctx context.Context, ws workspaces.Workspace, user identity.User, req TurnRequest, dropOnCancel bool) (TurnResult, error) {
	return s.runChatTurnOwned(ctx, ws, user, req, dropOnCancel, false)
}
func (s *Service) runChatTurnOwned(ctx context.Context, ws workspaces.Workspace, user identity.User, req TurnRequest, dropOnCancel, joinOnDeadline bool) (TurnResult, error) {
	if s.options.OfflineE2E {
		opts := chatTurnOptions()
		opts.joinOnDeadline = joinOnDeadline
		opts.dropOnCancel = dropOnCancel
		opts.retireOnError = req.captureRetirement
		return s.RunSessionTurnWith(ctx, ws, user, req, opts)
	}
	reply, e := NewReplyArtifact("")
	if e != nil {
		return TurnResult{}, core.Error{Kind: core.Internal, Detail: "prepare final reply: " + e.Error()}
	}
	defer reply.Close()
	opts := chatTurnOptions()
	if WantsReplyFile(req.Provider, s.manager.SkipPermissions()) {
		path := reply.Path()
		opts = replyTurnOptions(path)
		req.Prompt = reply.Prompt(req.Prompt)
	}
	opts.dropOnCancel = dropOnCancel
	opts.joinOnDeadline = joinOnDeadline
	opts.retireOnError = req.captureRetirement
	result, e := s.RunSessionTurnWith(ctx, ws, user, req, opts)
	if e != nil {
		return result, e
	}
	text, ok := FinalReplyText(result.Reply)
	if !ok {
		return result, upstream("agent completed without a final reply")
	}
	result.Reply = text
	return result, nil
}

// These source option constructors are shared by the real managed chat path.
func replyTurnOptions(path string) TurnOptions {
	return TurnOptions{DoneFile: &path, DoneFileValidator: func(text string) bool { _, ok := DecodeReply(text); return ok }, TranscriptFallback: true, KillOnStall: true, Oracle: true}
}
func chatTurnOptions() TurnOptions { return TurnOptions{KillOnStall: true, Oracle: true} }
func requiresValidatedResult(opts TurnOptions) bool {
	return opts.DoneFileValidator != nil && !opts.TranscriptFallback
}
func upstream(detail string) error { return core.Error{Kind: core.Upstream, Detail: detail} }
func stopped() error               { return core.Error{Kind: core.Conflict, Detail: "agent turn stopped"} }
func (s *Service) RequireOwnedResume(ctx context.Context, ws, user string, existing *string) error {
	if existing == nil {
		return nil
	}
	row, e := s.manager.Get(ctx, *existing)
	if e != nil {
		var domain core.Error
		if errors.As(e, &domain) && domain.Kind == core.NotFound {
			return nil
		}
		return e
	}
	if row.WorkspaceID != ws || row.CreatedBy != user {
		return core.Error{Kind: core.Forbidden, Detail: "cannot resume an assistant session owned by another user or workspace"}
	}
	return nil
}

// RunSessionTurnWith applies the source absolute deadline independently of
// startup. Explicit cancellation drains the owned startup; an absolute timeout
// returns while that owned worker retains its reservation through late cleanup.
func (s *Service) RunSessionTurnWith(ctx context.Context, ws workspaces.Workspace, user identity.User, req TurnRequest, opts TurnOptions) (TurnResult, error) {
	if ctx.Err() != nil {
		return TurnResult{}, stopped()
	}
	budget := s.absoluteTimeout
	if budget <= 0 {
		budget = TurnTimeout
	}
	turnCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// The worker owns values that can outlive an absolute-deadline return.
	req.Meta = append(json.RawMessage(nil), req.Meta...)
	if req.ExistingSessionID != nil {
		id := *req.ExistingSessionID
		req.ExistingSessionID = &id
	}
	if opts.DoneFile != nil {
		path := *opts.DoneFile
		opts.DoneFile = &path
	}
	if opts.QuietDone != nil {
		quiet := *opts.QuietDone
		opts.QuietDone = &quiet
	}
	type completion struct {
		result   TurnResult
		err      error
		panicked bool
		payload  any
	}
	done := make(chan completion, 1)
	s.turnMu.Lock()
	if s.closed {
		s.turnMu.Unlock()
		return TurnResult{}, core.Error{Kind: core.Conflict, Detail: "agent turn service is closed"}
	}
	s.turns.Add(1)
	s.turnMu.Unlock()
	go func() {
		defer s.turns.Done()
		out := completion{panicked: true}
		defer func() {
			if out.panicked {
				out.payload = recover()
			}
			done <- out
		}()
		out.result, out.err = s.runSessionTurnWith(ctx, turnCtx, ws, user, req, opts)
		out.panicked = false
	}()
	select {
	case <-ctx.Done():
		cancel()
		if opts.dropOnCancel {
			return TurnResult{}, stopped()
		}
		out := <-done // explicit Stop joins startup and cleanup, never a queued predecessor
		if opts.retireOnError {
			return out.result, errors.Join(stopped(), out.err)
		}
		return TurnResult{}, stopped()
	case <-turnCtx.Done():
		if ctx.Err() != nil {
			if !opts.dropOnCancel {
				out := <-done
				if opts.retireOnError {
					return out.result, errors.Join(stopped(), out.err)
				}
			}
			return TurnResult{}, stopped()
		}
		if opts.joinOnDeadline {
			out := <-done
			if opts.retireOnError {
				return out.result, errors.Join(upstream("agent turn absolute deadline exceeded (including session startup)"), out.err)
			}
		}
		return TurnResult{}, upstream("agent turn absolute deadline exceeded (including session startup)")
	case out := <-done:
		if ctx.Err() != nil {
			if opts.retireOnError {
				return out.result, errors.Join(stopped(), out.err)
			}
			return out.result, stopped()
		}
		if turnCtx.Err() != nil {
			if opts.retireOnError {
				return out.result, errors.Join(upstream("agent turn absolute deadline exceeded (including session startup)"), out.err)
			}
			return out.result, upstream("agent turn absolute deadline exceeded (including session startup)")
		}
		if out.panicked {
			panic(out.payload)
		}
		return out.result, out.err
	}
}

// One worker exclusively owns its result, admission token, turn hold and cleanup.
// None of those can transfer to an already-returned absolute-deadline caller.
func (s *Service) runSessionTurnWith(ctx, turnCtx context.Context, ws workspaces.Workspace, user identity.User, req TurnRequest, opts TurnOptions) (result TurnResult, err error) {
	if s.options.OfflineE2E {
		return s.runOfflineE2E(turnCtx, req, opts)
	}
	if e := s.RequireOwnedResume(turnCtx, ws.ID, user.ID, req.ExistingSessionID); e != nil {
		return result, e
	}
	created := false
	var release func()
	var hold *sessionmanager.TurnHold
	var retirement *sessionmanager.SessionRetirement
	captureRetirement := opts.retireOnError || opts.OwnedCancelCause != nil
	capture := func(value *sessionmanager.SessionRetirement) {
		retirement = value
		// Owned Manager methods have released their slot lock before callbacks.
		if value != nil && req.OnRetirement != nil {
			req.OnRetirement(value)
		}
	}
	attempt := func() {
		if opts.retireOnError && req.OnStartupAttempt != nil {
			req.OnStartupAttempt()
		}
	}

	defer func() {
		if opts.retireOnError {
			if err != nil && retirement != nil {
				err = errors.Join(err, s.manager.RetireOwnedSession(context.WithoutCancel(ctx), retirement, !created))
			}
		} else if result.SessionID != "" && err != nil && (opts.KillOnStall || ctx.Err() != nil) &&
			(opts.OwnedCancelCause == nil || !errors.Is(context.Cause(ctx), opts.OwnedCancelCause)) {
			cleanup := context.WithoutCancel(ctx)
			if created {
				_ = s.manager.KillSession(cleanup, result.SessionID)
			} else if ctx.Err() != nil && !opts.dropOnCancel {
				_ = s.manager.Suspend(cleanup, result.SessionID)
			}
		}

		if hold != nil {
			hold.Close()
		}
		if release != nil {
			release()
		}
		if ctx.Err() != nil && err != nil {
			if opts.retireOnError {
				err = errors.Join(stopped(), err)
			} else {
				err = stopped()
			}
		} else if turnCtx.Err() != nil && err != nil {
			if opts.retireOnError {
				err = errors.Join(upstream("agent turn absolute deadline exceeded (including session startup)"), err)
			} else {
				err = upstream("agent turn absolute deadline exceeded (including session startup)")
			}
		}
	}()
	cwd := req.CWD
	if canonical, e := filepath.EvalSymlinks(cwd); e == nil {
		if abs, e := filepath.Abs(canonical); e == nil {
			cwd = abs
		}
	}
	var row sessionmodel.Session
	existing := false
	if req.ExistingSessionID != nil {
		if found, e := s.manager.Get(turnCtx, *req.ExistingSessionID); e == nil {
			row = found
			existing = true
		}
	}
	startupCtx := context.WithoutCancel(turnCtx)
	if existing {
		release, err = acquireSessionLease(turnCtx, row.ID)
		if err != nil {
			return result, err
		}
		result.SessionID = row.ID
		if e := turnCtx.Err(); e != nil {
			return result, e
		}
		// Join admission/startup even if the owner cancels while a provider hook is
		// finishing. The manager already owns process rollback and generation locks.
		if captureRetirement {
			attempt()
			var acquired *sessionmanager.SessionRetirement
			acquired, err = s.manager.EnsureLiveOwned(startupCtx, row.ID)
			capture(acquired)
		} else {
			err = s.manager.EnsureLive(startupCtx, row.ID)
		}
		if err != nil {
			return result, err
		}
		result.SessionID = row.ID
		row, err = s.manager.Get(turnCtx, row.ID)
		if err != nil {
			return result, err
		}
	} else {
		if e := turnCtx.Err(); e != nil {
			return result, e
		}
		request := sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &req.Provider, Title: &req.Title, CWD: &cwd, Meta: req.Meta}
		if captureRetirement {
			attempt()
			var acquired *sessionmanager.SessionRetirement
			row, acquired, err = s.manager.CreateOwnedSession(startupCtx, ws, user.ID, request, nil)
			if acquired != nil {
				created = true
				result.SessionID = acquired.SessionID()
			}
			capture(acquired)
		} else {
			row, err = s.manager.Create(startupCtx, ws, user.ID, request, nil)
		}
		if err != nil {
			return result, err
		}
		created = true
		result.SessionID = row.ID
		release, err = acquireSessionLease(context.WithoutCancel(turnCtx), row.ID)
		if err != nil {
			return result, err
		}
	}
	if opts.retireOnError {
		opts.original = retirement
		hold, err = s.manager.HoldOwnedTurn(turnCtx, retirement)
		if err != nil {
			return result, err
		}
	} else {
		hold = s.manager.HoldForTurn(row.ID)
	}
	if e := turnCtx.Err(); e != nil {
		return result, e
	}
	if req.OnReady != nil {
		req.OnReady(row.ID)
	}
	if e := turnCtx.Err(); e != nil {
		return result, e
	}
	text, e := s.runTurn(turnCtx, row, cwd, req, opts)
	result.Reply = text
	return result, e
}

type sessionLease struct {
	token      chan struct{}
	references int
}

var turnLeases = struct {
	sync.Mutex
	entries map[string]*sessionLease
}{entries: map[string]*sessionLease{}}

func acquireSessionLease(ctx context.Context, id string) (func(), error) {
	turnLeases.Lock()
	entry := turnLeases.entries[id]
	if entry == nil {
		entry = &sessionLease{token: make(chan struct{}, 1)}
		entry.token <- struct{}{}
		turnLeases.entries[id] = entry
	}
	entry.references++
	turnLeases.Unlock()
	drop := func() {
		turnLeases.Lock()
		entry.references--
		if entry.references == 0 {
			delete(turnLeases.entries, id)
		}
		turnLeases.Unlock()
	}
	select {
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	case <-entry.token:
	}
	var once sync.Once
	return func() { once.Do(func() { entry.token <- struct{}{}; drop() }) }, nil
}
func SubmitConfirmFor(live int) time.Duration {
	d := 45*time.Second + time.Duration(live/10)*5*time.Second
	if d > 180*time.Second {
		return 180 * time.Second
	}
	return d
}
func normalizeWS(text string) string { return strings.Join(strings.Fields(text), " ") }
func ConfirmNeedle(prompt string) string {
	chars := []rune(normalizeWS(prompt))
	if len(chars) <= 24 {
		return string(chars)
	}
	start := len(chars) * 3 / 10
	end := min(start+60, len(chars))
	return string(chars[start:end])
}
func userTextHas(text *string, needle string) bool {
	return text != nil && strings.Contains(normalizeWS(*text), needle)
}
func IsInjectedReminderEcho(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 800 {
		return false
	}
	count := 0
	for _, sig := range []string{"write a response to the user", "Keep going until the task is fully resolved", "Remember to use skills", "invoke it with the Skill tool"} {
		if strings.Contains(text, sig) {
			count++
		}
	}
	return count >= 2
}
func waitTurn(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func validDoneFile(opts TurnOptions) (*string, *time.Time) {
	if opts.DoneFile == nil {
		return nil, nil
	}
	bytes, e := os.ReadFile(*opts.DoneFile)
	if e != nil || !validUTF8(bytes) {
		return nil, nil
	}
	text := strings.TrimSpace(string(bytes))
	if text == "" || opts.DoneFileValidator != nil && !opts.DoneFileValidator(text) {
		return nil, nil
	}
	var stamp *time.Time
	if info, e := os.Stat(*opts.DoneFile); e == nil {
		v := info.ModTime()
		stamp = &v
	}
	return &text, stamp
}
func (s *Service) claudePath(row sessionmodel.Session, cwd string) *string {
	if row.Provider != "claude" || row.ProviderSessionID == nil {
		return nil
	}
	roots := s.manager.TranscriptRootsFor(row)
	return roots.ClaudeSessionFile(cwd, *row.ProviderSessionID)
}
func readCodexOrdinal(path *string) uint64 {
	if path == nil {
		return 0
	}
	bytes, e := os.ReadFile(*path)
	if e != nil || !validUTF8(bytes) {
		return 0
	}
	return transcript.CodexLastOrdinal(string(bytes))
}
