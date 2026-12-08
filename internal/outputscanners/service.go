// Package outputscanners composes the source AuthScanner and PromptGuard over
// actual PTY output. It grants no input authority and never creates sessions.
package outputscanners

import (
	"context"
	"errors"
	"log/slog"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/promptguard"
	"sync"
	"time"
)

type Manager interface {
	Input(context.Context, string, []byte) error
	RecordApprovalTrail(string, string)
}
type Notices interface {
	Create(context.Context, notifications.NewNotice) (notifications.Notice, error)
}
type Options struct {
	Notifications Notices
	Logger        *slog.Logger
	Now           func() time.Time
}
type streamLease struct {
	ctx    context.Context
	cancel context.CancelFunc
}

type Service struct {
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	closed        bool
	manager       Manager
	bound         bool
	tasks         sync.WaitGroup
	tails         map[string][]byte
	flagged       map[string]bool
	approvalTails map[string][]byte
	approved      map[string]time.Time
	options       Options
	streams       map[string]*streamLease
}

func New(parent context.Context, options Options) (*Service, error) {
	if parent == nil || options.Notifications == nil {
		return nil, errors.New("output scanners require actual lifetime and notification service")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	ctx, cancel := context.WithCancel(parent)
	return &Service{ctx: ctx, cancel: cancel, options: options, tails: map[string][]byte{}, flagged: map[string]bool{}, approvalTails: map[string][]byte{}, approved: map[string]time.Time{}, streams: map[string]*streamLease{}}, nil
}

// SetManager mirrors the source once-only weak binding. The Go lifetime is
// explicit: Close drops this borrowed reference after joining accepted tasks.
func (s *Service) SetManager(manager Manager) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.bound && !s.closed {
		s.manager = manager
		s.bound = true
	}
}

var reauthNeedles = []string{"run `claude login`", "run 'claude login'", "claude login", "codex login", "run `codex login`", "authentication required", "session expired", "please sign in", "please log in", "please login", "sign in to continue", "you are not logged in", "not authenticated"}

// Source CompositeScanner runs AuthScanner first, then PromptGuard. State and
// task admission share one lock so permanent closure cannot race WaitGroup.Add.
func (s *Service) OnOutput(id, provider string, chunk []byte) {
	s.onOutput(id, provider, chunk, nil, nil)
}
func (s *Service) onOutput(id, provider string, chunk []byte, lease *streamLease, input func(context.Context, []byte) error) {
	if provider == "shell" {
		return
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil || lease != nil && s.streams[id] != lease {
		s.mu.Unlock()
		return
	}
	if !s.flagged[id] {
		tail := s.tails[id]
		_, hit := promptguard.ScanChunk(&tail, chunk, reauthNeedles, 256)
		s.tails[id] = tail
		if hit {
			s.flagged[id] = true
			delete(s.tails, id)
			s.tasks.Add(1)
			go s.notifyAuth(id, provider)
		}
	}
	now := s.options.Now()
	if at, ok := s.approved[id]; ok && now.Sub(at) < 5*time.Second {
		s.mu.Unlock()
		return
	}
	tail := s.approvalTails[id]
	keys := promptguard.DetectApprovalInChunk(provider, &tail, chunk)
	s.approvalTails[id] = tail
	if len(keys) > 0 {
		s.approved[id] = now
		delete(s.approvalTails, id)
		if manager := s.manager; manager != nil {
			s.tasks.Add(1)
			callCtx := s.ctx
			if lease != nil {
				callCtx = lease.ctx
			}
			go s.approve(callCtx, manager, id, provider, keys, input)
		}
	}
	s.mu.Unlock()
}
func (s *Service) notifyAuth(id, provider string) {
	defer s.tasks.Done()
	display := provider
	switch provider {
	case "claude":
		display = "Claude"
	case "codex":
		display = "Codex"
	}
	source := "session_auth:" + id
	_, e := s.options.Notifications.Create(s.ctx, notifications.NewNotice{Kind: events.NoticeKindCredential, Severity: events.NoticeSeverityError, Title: display + ": re-authentication required", Body: "An agent session detected a re-authentication prompt. Re-authenticate " + display + " to continue.", SourceKey: &source, Action: &events.NoticeAction{Kind: events.NoticeActionReauth, Target: provider}, UserID: nil})
	if e != nil {
		s.options.Logger.Warn("mid-session auth notice", "error", e)
	}
}
func (s *Service) approve(ctx context.Context, manager Manager, id, provider string, keys []byte, input func(context.Context, []byte) error) {
	defer s.tasks.Done()
	if input == nil {
		input = func(ctx context.Context, data []byte) error { return manager.Input(ctx, id, data) }
	}
	if e := input(ctx, keys); e != nil {
		s.options.Logger.Warn("prompt-guard: could not send approval keys", "session", id, "provider", provider, "error", e)
		return
	}
	s.options.Logger.Info("prompt-guard: auto-approved a trust/permission prompt", "session", id, "provider", provider)
	manager.RecordApprovalTrail(id, provider)
}
func (s *Service) OnSessionEnd(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tails, id)
	delete(s.flagged, id)
	delete(s.approvalTails, id)
	delete(s.approved, id)
	if lease := s.streams[id]; lease != nil {
		lease.cancel()
		delete(s.streams, id)
	}
}
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.cancel()
	s.mu.Unlock()
	s.tasks.Wait()
	s.mu.Lock()
	s.manager = nil
	clear(s.tails)
	clear(s.flagged)
	clear(s.approvalTails)
	clear(s.approved)
	clear(s.streams)
	s.mu.Unlock()
}

// BindSession scopes state cleanup and input to one actual observer incarnation.
// A replaced observer may finish later, but cannot erase the new stream's tail,
// emit new work, or deliver old approval bytes to a different process.
func (s *Service) BindSession(id, provider string, input func(context.Context, []byte) error) (func([]byte), func()) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return func([]byte) {}, func() {}
	}
	if old := s.streams[id]; old != nil {
		old.cancel()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	lease := &streamLease{ctx: ctx, cancel: cancel}
	s.streams[id] = lease
	delete(s.tails, id)
	delete(s.flagged, id)
	delete(s.approvalTails, id)
	delete(s.approved, id)
	s.mu.Unlock()
	return func(chunk []byte) { s.onOutput(id, provider, chunk, lease, input) }, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		lease.cancel()
		if s.streams[id] != lease {
			return
		}
		delete(s.streams, id)
		delete(s.tails, id)
		delete(s.flagged, id)
		delete(s.approvalTails, id)
		delete(s.approved, id)
	}
}
