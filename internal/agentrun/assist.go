package agentrun

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const LivePoll = 900 * time.Millisecond

type AgentTurn struct {
	Workspace workspaces.Workspace
	User      identity.User
	Request   TurnRequest
	DoneFile  *string
	QuietDone *time.Duration
}

func (s *Service) RunAgentTurn(ctx context.Context, turn AgentTurn) (TurnResult, error) {
	return s.runAgentTurn(ctx, turn, false)
}

// RunOwnedAgentTurn joins this turn's startup and cleanup on cancellation and
// absolute timeout before returning. Scratch owners may then remove their
// private directory without a late startup recreating it. Unlike RunAgentTurn,
// it deliberately waits for accepted uncooperative startup; it never waits for
// unrelated service turns. Hosts must still Close the shared service at exit.
func (s *Service) RunOwnedAgentTurn(ctx context.Context, turn AgentTurn) (TurnResult, error) {
	return s.runAgentTurn(ctx, turn, true)
}

func (s *Service) runAgentTurn(ctx context.Context, turn AgentTurn, owned bool) (TurnResult, error) {
	if turn.DoneFile == nil {
		return s.runChatTurnOwned(ctx, turn.Workspace, turn.User, turn.Request, !owned, owned)
	}
	opts := TurnOptions{DoneFile: turn.DoneFile, DoneFileValidator: func(text string) bool { return strings.TrimSpace(text) != "" }, KillOnStall: true, QuietDone: turn.QuietDone}
	opts.dropOnCancel = !owned
	opts.joinOnDeadline = owned
	return s.RunSessionTurnWith(ctx, turn.Workspace, turn.User, turn.Request, opts)
}
func (s *Service) KillSession(ctx context.Context, id string) error {
	return s.manager.KillSession(ctx, id)
}

type TurnRunner interface {
	RunAgentTurn(context.Context, AgentTurn) (TurnResult, error)
	KillSession(context.Context, string) error
}

var _ TurnRunner = (*Service)(nil)

type AssistSlots struct {
	mu     sync.Mutex
	claims map[string]*AssistClaim
}
type AssistClaim struct {
	slots               *AssistSlots
	key                 string
	stopped             atomic.Bool
	signal              chan struct{}
	stopOnce, closeOnce sync.Once
	closed              atomic.Bool
}

func (s *AssistSlots) Claim(key string) *AssistClaim {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claims == nil {
		s.claims = map[string]*AssistClaim{}
	}
	if s.claims[key] != nil {
		return nil
	}
	claim := &AssistClaim{slots: s, key: key, signal: make(chan struct{})}
	s.claims[key] = claim
	return claim
}
func (s *AssistSlots) Stop(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	claim := s.claims[key]
	if claim == nil {
		return false
	}
	claim.stopped.Store(true)
	claim.stopOnce.Do(func() { close(claim.signal) })
	return true
}
func (c *AssistClaim) Key() string   { return c.key }
func (c *AssistClaim) Stopped() bool { return c.stopped.Load() }

// Close unregisters only this generation before admitting another document job.
func (c *AssistClaim) Close() {
	c.closeOnce.Do(func() {
		c.slots.mu.Lock()
		defer c.slots.mu.Unlock()
		if c.slots.claims[c.key] == c {
			delete(c.slots.claims, c.key)
		}
		c.closed.Store(true)
	})
}

type AssistStage string

const (
	AssistLoad     AssistStage = "load"
	AssistTurn     AssistStage = "turn"
	AssistDeadline AssistStage = "deadline"
	AssistParse    AssistStage = "parse"
	AssistApply    AssistStage = "apply"
)

type AssistStateKind uint8

const (
	AssistRunning AssistStateKind = iota
	AssistApplying
	AssistStateApplied
	AssistStateStopped
	AssistStateFailed
)

type AssistState struct {
	Kind      AssistStateKind
	SessionID *string
	Stage     AssistStage
	Err       error
}
type AssistOutcomeKind uint8

const (
	AssistApplied AssistOutcomeKind = iota
	AssistStopped
	AssistFailed
)

type AssistOutcome[A any] struct {
	Kind      AssistOutcomeKind
	Applied   *A
	SessionID *string
	Stage     AssistStage
	Err       error
}
type AssistLive struct {
	Path  *string
	Cap   uint64
	Base  []byte
	Every time.Duration
}
type AssistTarget[P, A any] interface {
	BusyKey() string
	Load(context.Context) error
	Prompt() string
	Turn(string) AgentTurn
	TurnCap() *time.Duration
	Live() AssistLive
	OnLive([]byte)
	Remember(context.Context, string, bool)
	Parse(context.Context, string) (P, error)
	Apply(context.Context, P, string) (A, error)
	Report(AssistState)
}

func asciiBlank(b []byte) bool {
	for _, c := range b {
		switch c {
		case ' ', '\n', '\r', '\t', '\v', '\f':
		default:
			return false
		}
	}
	return true
}

// RunAssistJob preserves the source staged document protocol. Test targets may
// be deterministic adapters; the production runner is the concrete Service.
func RunAssistJob[P, A any](ctx context.Context, runner TurnRunner, target AssistTarget[P, A], claim *AssistClaim) AssistOutcome[A] {
	fail := func(stage AssistStage, e error, sid *string) AssistOutcome[A] {
		target.Report(AssistState{Kind: AssistStateFailed, Stage: stage, Err: e})
		return AssistOutcome[A]{Kind: AssistFailed, Stage: stage, Err: e, SessionID: sid}
	}
	if claim == nil || claim.closed.Load() || claim.key != target.BusyKey() {
		return fail(AssistLoad, core.Error{Kind: core.Internal, Detail: "assist job run without its document's claim"}, nil)
	}
	if e := target.Load(ctx); e != nil {
		return fail(AssistLoad, e, nil)
	}
	turn := target.Turn(target.Prompt())
	var readyMu sync.Mutex
	var known *string
	// An abort may race with late OnReady. The first published identity is
	// killed at most once before joining, even if it arrives after the abort.
	aborting, killed, killBorrowed := false, false, false
	killKnown := func() {
		readyMu.Lock()
		var id string
		if known != nil && !killed && (killBorrowed || turn.Request.ExistingSessionID == nil || *turn.Request.ExistingSessionID != *known) {
			id = *known
			killed = true
		}
		readyMu.Unlock()
		if id != "" {
			if e := runner.KillSession(context.WithoutCancel(ctx), id); e != nil {
				slog.Warn("assist kill aborted session", "session", id, "error", e)
			}
		}
	}
	originalReady := turn.Request.OnReady
	turn.Request.OnReady = func(id string) {
		readyMu.Lock()
		copy := id
		known = &copy
		abort := aborting
		readyMu.Unlock()
		if abort {
			killKnown()
			return
		}
		if originalReady != nil {
			originalReady(id)
		}
		target.Report(AssistState{Kind: AssistRunning, SessionID: &copy})
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type settled struct {
		result TurnResult
		err    error
	}
	done := make(chan settled, 1)
	go func() { r, e := runner.RunAgentTurn(runCtx, turn); done <- settled{r, e} }()
	live := target.Live()
	every := live.Every
	if every <= 0 {
		every = LivePoll
	}
	var tick <-chan time.Time
	var timer *time.Ticker
	if live.Path != nil {
		timer = time.NewTicker(every)
		tick = timer.C
		defer timer.Stop()
	}
	var capTick <-chan time.Time
	var capTimer *time.Timer
	if cap := target.TurnCap(); cap != nil {
		capTimer = time.NewTimer(*cap)
		capTick = capTimer.C
		defer capTimer.Stop()
	}
	stopPreview := func() {
		tick = nil
		if timer != nil {
			timer.Stop()
		}
	}
	abortTurn := func(capExpired bool) {
		stopPreview()
		readyMu.Lock()
		aborting = true
		killBorrowed = capExpired
		readyMu.Unlock()
		cancel()
		killKnown()
	}
	last := append([]byte{}, live.Base...)
	var gate StatGate
	stopSignal := claim.signal
	deadline, ownerStopped := false, false
	var result settled
loop:
	for {
		select {
		case result = <-done:
			break loop
		case <-capTick:
			deadline = true
			abortTurn(true)
			result = <-done
			break loop
		case <-ctx.Done():
			ownerStopped = true
			abortTurn(false)
			result = <-done
			break loop
		case <-stopSignal:
			stopSignal = nil
			tick = nil
			if timer != nil {
				timer.Stop()
			}
		case <-tick:
			if claim.Stopped() {
				continue
			}
			poll := Blocking(func() FilePoll { return gate.Poll(*live.Path, live.Cap) })
			if poll.Kind == FileTooLarge {
				slog.Warn("assist live preview ignored over cap", "path", *live.Path, "bytes", poll.Size, "cap", live.Cap)
				continue
			}
			if poll.Kind != FileChanged || bytes.Equal(last, poll.Bytes) || asciiBlank(poll.Bytes) {
				continue
			}
			last = append(last[:0], poll.Bytes...)
			target.OnLive(last)
		}
	}
	readyMu.Lock()
	sid := known
	readyMu.Unlock()
	if result.err == nil {
		copy := result.result.SessionID
		sid = &copy
	}
	stage := AssistTurn
	if deadline {
		stage = AssistDeadline
		cap := target.TurnCap()
		result.err = upstream(fmt.Sprintf("the agent turn exceeded %d minutes and was stopped", int64(*cap/time.Minute)))
	}
	if sid != nil {
		target.Remember(context.WithoutCancel(ctx), *sid, result.err == nil)
	}
	if claim.Stopped() || ownerStopped || ctx.Err() != nil {
		target.Report(AssistState{Kind: AssistStateStopped})
		return AssistOutcome[A]{Kind: AssistStopped, SessionID: sid}
	}
	if result.err != nil {
		return fail(stage, result.err, sid)
	}
	proposal, e := target.Parse(ctx, result.result.Reply)
	if e != nil {
		return fail(AssistParse, e, sid)
	}
	target.Report(AssistState{Kind: AssistApplying})
	applied, e := target.Apply(ctx, proposal, result.result.SessionID)
	if e != nil {
		return fail(AssistApply, e, sid)
	}
	target.Report(AssistState{Kind: AssistStateApplied})
	return AssistOutcome[A]{Kind: AssistApplied, Applied: &applied, SessionID: sid}
}
