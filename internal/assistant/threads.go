package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/assistantdocs"
	"otto/internal/assistantrepo"
	"otto/internal/chronotime"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessiontranscript"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspacehttp"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"time"
)

type ThreadOptions struct {
	Store       *state.Store
	Manager     *sessionmanager.Manager
	Events      *events.Bus
	Contexts    *contextengine.Engine
	Transcripts *sessiontranscript.Resolver
	DataDir     string
}
type Threads struct {
	o         ThreadOptions
	repo      *assistantrepo.Repo
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	wg        sync.WaitGroup
	closeOnce sync.Once
	done      chan struct{}
}
type SendReq struct {
	Text          string   `json:"text"`
	AttachmentIDs []string `json:"attachment_ids"`
	Origin        *string  `json:"origin"`
	Voice         bool     `json:"voice"`
}
type SendResp struct {
	Turn   assistantrepo.Turn   `json:"turn"`
	Route  RouteDecision        `json:"route"`
	Thread assistantrepo.Thread `json:"thread"`
}

func NewThreads(parent context.Context, o ThreadOptions) (*Threads, error) {
	if parent == nil || o.Store == nil || o.Manager == nil || o.Events == nil || o.Contexts == nil || o.Transcripts == nil || o.DataDir == "" {
		return nil, errors.New("assistant threads: actual store, manager, events, context engine, transcript resolver, data directory and parent required")
	}
	ctx, cancel := context.WithCancel(parent)
	return &Threads{o: o, repo: assistantrepo.New(o.Store), ctx: ctx, cancel: cancel, done: make(chan struct{})}, nil
}
func (s *Threads) begin(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "assistant is stopping"}
	}
	s.wg.Add(1)
	s.mu.Unlock()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return owned, func() { stop(); cancel(); s.wg.Done() }, nil
}

// accepted spawns only while a caller already owns an admitted operation. The
// existing count prevents Add racing a zero-count Close wait.
func (s *Threads) accepted(work func()) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			if p := recover(); p != nil {
				slog.ErrorContext(s.ctx, "assistant: owned task panicked", "panic", p)
			}
		}()
		work()
	}()
}
func (s *Threads) Close(ctx context.Context) error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.cancel()
		s.mu.Unlock()
		go func() { s.wg.Wait(); close(s.done) }()
	})
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Threads) WithStatus(ctx context.Context, t assistantrepo.Thread) assistantrepo.Thread {
	t.Status = "asleep"
	if IsInFlight(t.ID) {
		t.Status = "working"
	} else if t.SessionID != nil && s.o.Manager.IsLive(*t.SessionID) {
		if row, e := s.o.Manager.Get(ctx, *t.SessionID); e == nil {
			switch row.Status {
			case sessionmodel.Exited:
				t.Status = "asleep"
			case sessionmodel.Working:
				t.Status = "working"
			default:
				t.Status = "idle"
			}
		} else {
			t.Status = "idle"
		}
	}
	return t
}
func wire(v any) json.RawMessage {
	b, e := json.Marshal(v)
	if e != nil {
		return json.RawMessage("null")
	}
	return b
}
func (s *Threads) emitTurn(owner string, t assistantrepo.Turn, thread *assistantrepo.Thread) {
	var raw *json.RawMessage
	if thread != nil {
		v := wire(thread)
		raw = &v
	}
	_, _ = s.o.Events.Publish(events.AssistantTurn{UserID: owner, ThreadID: t.ThreadID, Turn: wire(t), Thread: raw})
}
func (s *Threads) systemTurn(ctx context.Context, owner, thread, kind, text string, data json.RawMessage) {
	t, e := s.repo.AddTurn(ctx, assistantrepo.NewTurn{ThreadID: thread, Role: "system", Kind: kind, Text: text, Data: data})
	if e == nil {
		s.emitTurn(owner, t, nil)
	}
}
func (s *Threads) LoadSettings(ctx context.Context, owner string) (RoutingSettings, []LimitState) {
	cfg := DefaultRoutingSettings()
	row, e := s.repo.Routing(ctx, owner)
	if e != nil || row == nil {
		return cfg, []LimitState{}
	}
	if v, e := parseStoredSettings(row.Rules); e == nil {
		cfg = v
	}
	cfg.AutoFailover = row.AutoFailover
	cfg.MemoryApproval = row.MemoryApproval
	cfg.UpdatedAt = cloneString(row.UpdatedAt)
	limits, e := parseStoredLimits(row.Limits)
	if e != nil {
		limits = []LimitState{}
	}
	return cfg, ExpireLimits(limits, chronotime.Now())
}
func (s *Threads) SaveSettings(ctx context.Context, owner string, cfg RoutingSettings) error {
	return s.repo.PutRouting(ctx, owner, wire(map[string]any{"targets": cfg.Targets, "extra_keywords": cfg.ExtraKeywords}), cfg.AutoFailover, cfg.MemoryApproval)
}
func routeFor(t assistantrepo.Thread, cfg RoutingSettings, limited []string, text string, voice bool) RouteDecision {
	var pin, current *RouteTarget
	if t.RoutePinned {
		v := ThreadRoute(t)
		pin = &v
	}
	if t.SessionID != nil {
		v := ThreadRoute(t)
		current = &v
	}
	return Decide(RouteInput{Text: text, Voice: voice, Settings: cfg, Pin: pin, Current: current, Limited: limited, Failover: cfg.AutoFailover || t.FailoverChoice == "switch"})
}
func (s *Threads) Preview(ctx context.Context, owner, text string, thread *string, voice bool) (RouteDecision, error) {
	cfg, limits := s.LoadSettings(ctx, owner)
	limited := LimitedProviders(limits, chronotime.Now())
	if thread != nil {
		row, e := s.repo.GetThread(ctx, owner, *thread)
		if e != nil {
			return RouteDecision{}, e
		}
		return routeFor(row, cfg, limited, text, voice), nil
	}
	return Decide(RouteInput{Text: text, Voice: voice, Settings: cfg, Limited: limited, Failover: cfg.AutoFailover}), nil
}
func checkText(label, text string, limit int) error {
	if strings.TrimSpace(text) == "" {
		return core.Error{Kind: core.Invalid, Detail: label + " is required"}
	}
	if len(text) > limit {
		return core.Error{Kind: core.PayloadTooLarge, Detail: fmt.Sprintf("%s exceeds %d KiB", label, limit/1024)}
	}
	return nil
}
func (s *Threads) Send(ctx context.Context, owner, threadID string, req SendReq, forced *RouteTarget) (SendResp, error) {
	ctx, release, e := s.begin(ctx)
	if e != nil {
		return SendResp{}, e
	}
	defer release()
	if e = checkText("text", req.Text, MaxTurnBytes); e != nil {
		return SendResp{}, e
	}
	origin := "app"
	if req.Origin != nil {
		origin = *req.Origin
	}
	switch origin {
	case "app", "thread", "bar", "phone", "channel":
	default:
		return SendResp{}, core.Error{Kind: core.Invalid, Detail: "origin must be one of app|thread|bar|phone|channel"}
	}
	thread, e := s.repo.GetThread(ctx, owner, threadID)
	if e != nil {
		return SendResp{}, e
	}
	if s.WithStatus(ctx, thread).Status == "working" {
		return SendResp{}, core.Error{Kind: core.Conflict, Detail: "the assistant is still answering the previous message in this thread"}
	}
	claim := ClaimTurn(threadID)
	if claim == nil {
		return SendResp{}, core.Error{Kind: core.Conflict, Detail: "the assistant is still answering in this thread"}
	}
	launched := false
	defer func() {
		if !launched {
			claim.Release()
		}
	}()
	cfg, limits := s.LoadSettings(ctx, owner)
	decision := routeFor(thread, cfg, LimitedProviders(limits, chronotime.Now()), req.Text, req.Voice)
	if forced != nil {
		decision.Provider = forced.Provider
		decision.Model = cloneString(forced.Model)
		decision.AccountID = cloneString(forced.AccountID)
		decision.Reason = "failover"
	}
	if !NeedsNewSession(thread, decision) {
		decision.Model = cloneString(thread.Model)
		decision.AccountID = cloneString(thread.AccountID)
	}
	attachments, e := s.repo.Attachments(ctx, owner, threadID, req.AttachmentIDs)
	if e != nil {
		return SendResp{}, e
	}
	turn, e := s.repo.AddTurn(ctx, assistantrepo.NewTurn{ThreadID: threadID, Role: "user", Kind: "message", Text: req.Text, Provider: stringPointer(decision.Provider), Model: decision.Model, RouteReason: stringPointer(decision.Reason), Attachments: attachments, Data: wire(map[string]string{"origin": origin})})
	if e != nil {
		return SendResp{}, e
	}
	fresh, e := s.repo.GetThread(ctx, owner, threadID)
	if e != nil {
		return SendResp{}, e
	}
	fresh = s.WithStatus(ctx, fresh)
	s.emitTurn(owner, turn, &fresh)
	s.accepted(func() { defer claim.Release(); _ = s.driveTurn(owner, thread, decision, attachments, claim) })
	launched = true
	return SendResp{turn, decision, fresh}, nil
}
func (s *Threads) ensureWorkspace(ctx context.Context, owner, provider string) (string, error) {
	dir := assistantdocs.AssistantDir(s.o.DataDir, owner)
	if e := os.MkdirAll(transcript.JoinPath(dir, "inbox"), 0777); e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "assistant workspace: " + e.Error()}
	}
	_, _, _ = s.o.Contexts.Provision(ctx, workspacehttp.ContextConfig{ExtraContextMD: PersonaMD, IncludeMemory: false}, dir, provider, nil)
	return dir, nil
}
func (s *Threads) openSession(ctx context.Context, owner string, thread assistantrepo.Thread, target RouteTarget) (sessionmodel.Session, error) {
	if !ValidProvider(target.Provider) {
		return sessionmodel.Session{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("provider '%s'", target.Provider)}
	}
	ws, e := workspaces.New(s.o.Store).Get(ctx, "scratch")
	if e != nil {
		return sessionmodel.Session{}, e
	}
	cwd, e := s.ensureWorkspace(ctx, owner, target.Provider)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	metadata := map[string]any{"source": "assistant", "assistant_thread": thread.ID, "work": map[string]string{"origin": "assistant"}}
	if target.AccountID != nil && *target.AccountID != "" {
		metadata["account_id"] = *target.AccountID
	}
	title := "Assistant"
	if strings.TrimSpace(thread.Title) != "" {
		title = "Assistant: " + strings.TrimSpace(thread.Title)
	}
	row, e := s.o.Manager.Create(ctx, ws, owner, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: stringPointer(target.Provider), Title: &title, CWD: &cwd, Model: target.Model, Meta: wire(metadata)}, nil)
	if e != nil {
		return row, e
	}
	e = s.repo.SetThreadSession(ctx, thread.ID, &row.ID, target.Provider, target.Model, target.AccountID)
	return row, e
}
func (s *Threads) sessionForTurn(ctx context.Context, owner string, t assistantrepo.Thread, target RouteTarget, switching bool) (sessionmodel.Session, bool, error) {
	if !switching && t.SessionID != nil {
		row, e := s.o.Manager.Get(ctx, *t.SessionID)
		if e == nil {
			if row.Archived {
				_, e = s.o.Manager.Unarchive(ctx, row.ID)
			}
			if e == nil {
				e = s.o.Manager.EnsureLive(ctx, row.ID)
			}
			if e == nil && s.o.Manager.IsLive(row.ID) {
				row, e = s.o.Manager.Get(ctx, row.ID)
				if e == nil {
					return row, false, nil
				}
			}
		}
	}
	row, e := s.openSession(ctx, owner, t, target)
	return row, true, e
}
func (s *Threads) handoff(ctx context.Context, owner string, t assistantrepo.Thread) *string {
	turns, e := s.repo.ListTurns(ctx, t.ID, nil, 13)
	if e != nil || len(turns) < 2 {
		return nil
	}
	turns = turns[:len(turns)-1]
	profile := ""
	if !t.Incognito {
		if doc, e := assistantdocs.ReadProfile(assistantdocs.AssistantDir(s.o.DataDir, owner)); e == nil {
			profile = doc.Content
		}
	}
	v := HandoffPacket(t.Title, turns, profile)
	return &v
}
func (s *Threads) IndexReplies(ctx context.Context, owner, thread string, session sessionmodel.Session, index *ReplyIndex) int {
	ctx, release, e := s.begin(ctx)
	if e != nil {
		return 0
	}
	defer release()
	return s.indexReplies(ctx, owner, thread, session, index)
}
func (s *Threads) indexReplies(ctx context.Context, owner, thread string, session sessionmodel.Session, index *ReplyIndex) int {
	resolved, reason := s.o.Transcripts.Resolve(ctx, session)
	if reason != nil {
		return 0
	}
	count := 0
	for _, r := range index.Replies(resolved.Provider, resolved.Path) {
		t, e := s.repo.UpsertIndexedTurn(ctx, assistantrepo.NewTurn{ThreadID: thread, Role: "assistant", Kind: "message", Text: r.Text, Provider: stringPointer(session.Provider), Model: r.Model, SessionID: &session.ID, SourceRef: stringPointer(session.ID + ":" + r.ID)})
		if e == nil && t != nil {
			s.emitTurn(owner, *t, nil)
			count++
		}
	}
	return count
}
func sleepFor(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func (s *Threads) driveTurn(owner string, thread assistantrepo.Thread, d RouteDecision, attachments []assistantrepo.Attachment, claim *TurnClaim) error {
	if claim.Context().Err() != nil || s.ctx.Err() != nil {
		return nil
	}
	target := RouteTarget{d.Provider, d.Model, d.AccountID}
	switching := NeedsNewSession(thread, d)
	if switching && thread.SessionID != nil {
		why := "better fit for this request"
		switch d.Reason {
		case "mention":
			why = "you asked for it"
		case "pin":
			why = "pinned"
		case "failover":
			why = "limit failover"
		}
		s.systemTurn(s.ctx, owner, thread.ID, "route", "Switched to "+DisplayProvider(target.Provider)+" ("+why+").", wire(map[string]any{"from": ThreadRoute(thread), "to": target, "reason": d.Reason}))
	}
	session, fresh, e := s.sessionForTurn(s.ctx, owner, thread, target, switching)
	if e != nil {
		s.systemTurn(s.ctx, owner, thread.ID, "message", "Couldn't start "+DisplayProvider(target.Provider)+": "+e.Error(), nil)
		return e
	}
	ctx, cancel := context.WithCancel(s.ctx)
	stop := context.AfterFunc(claim.Context(), cancel)
	defer stop()
	defer cancel()
	cleanup := func() error {
		e := s.o.Manager.Suspend(context.WithoutCancel(s.ctx), session.ID)
		claim.setStopError(e)
		return e
	}
	if ctx.Err() != nil {
		return cleanup()
	}
	var handoff *string
	if fresh {
		handoff = s.handoff(ctx, owner, thread)
	}
	prompt := ComposePrompt(d.Text, attachments, handoff)
	hold := s.o.Manager.HoldForTurn(session.ID)
	defer hold.Close()
	if !s.o.Manager.SubmitPrompt(ctx, session.ID, prompt) {
		if ctx.Err() != nil {
			return cleanup()
		}
		s.systemTurn(ctx, owner, thread.ID, "message", "Couldn't deliver the message — the session exited before it was ready. Try again.", nil)
		return core.Error{Kind: core.Internal, Detail: "session died before the prompt"}
	}
	s.o.Manager.RecordUserMessage(ctx, session.ID, d.Text)
	started, lastIndex := time.Now(), time.Now()
	ix := ReplyIndex{}
	for sleepFor(ctx, 1500*time.Millisecond) {
		h := s.o.Manager.LiveHandle(session.ID)
		if h == nil || time.Since(started) >= 45*time.Minute || (time.Since(started) >= 8*time.Second && time.Since(h.LastOutputAt()) >= 7*time.Second) {
			break
		}
		if time.Since(lastIndex) >= 15*time.Second {
			lastIndex = time.Now()
			s.indexReplies(ctx, owner, thread.ID, session, &ix)
		}
	}
	if ctx.Err() != nil {
		return cleanup()
	}
	for i := 0; i < 3; i++ {
		if s.indexReplies(ctx, owner, thread.ID, session, &ix) > 0 {
			break
		}
		if !sleepFor(ctx, 2*time.Second) {
			return cleanup()
		}
	}
	screen := ""
	if h := s.o.Manager.LiveHandle(session.ID); h != nil {
		screen = strings.Join(h.ScreenRows(), "\n")
	}
	if hit := DetectLimit(screen); hit != nil {
		_, snapshot := s.LoadSettings(ctx, owner)
		seen := false
		for _, state := range snapshot {
			if state.Limited && state.Provider == target.Provider && state.Message == hit.Message {
				seen = true
				break
			}
		}
		if !seen {
			s.onLimit(ctx, owner, thread.ID, target, *hit, "pty")
		}
	}
	if t, e := s.repo.GetThread(ctx, owner, thread.ID); e == nil {
		if turns, e := s.repo.ListTurns(ctx, t.ID, nil, 1); e == nil && len(turns) > 0 {
			t = s.WithStatus(ctx, t)
			if t.Status == "working" {
				t.Status = "idle"
			}
			s.emitTurn(owner, turns[len(turns)-1], &t)
		}
	}
	return nil
}
