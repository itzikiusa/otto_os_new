package agenttasksnudge

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/promptguard"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionnested"
	"otto/internal/textutil"
)

// Service owns the daemon's single sweep loop and the working-clock registry.
// Close admission and join it before closing the manager or borrowed state.
type Service struct {
	ctx          context.Context
	cancel       context.CancelFunc
	manager      *sessionmanager.Manager
	activity     *activityrepo.Repo
	events       *events.Bus
	mu           sync.Mutex
	closed       bool
	workers      sync.WaitGroup
	loops        sync.WaitGroup
	firstWorking map[string]time.Time
	wake         chan struct{}
	tick, idle   time.Duration
}

func New(parent context.Context, manager *sessionmanager.Manager, activity *activityrepo.Repo, bus *events.Bus) (*Service, error) {
	s, e := newService(parent, manager, activity, bus)
	if e != nil {
		return nil, e
	}
	s.start()
	return s, nil
}
func newService(parent context.Context, manager *sessionmanager.Manager, activity *activityrepo.Repo, bus *events.Bus) (*Service, error) {
	if parent == nil || manager == nil || activity == nil || bus == nil {
		return nil, errors.New("task nudger requires lifetime, real manager, activity repository and event bus")
	}
	ctx, cancel := context.WithCancel(parent)
	return &Service{ctx: ctx, cancel: cancel, manager: manager, activity: activity, events: bus, firstWorking: map[string]time.Time{}, wake: make(chan struct{}, 1), tick: Tick, idle: IdleTick}, nil
}
func (s *Service) admit(caller context.Context) (context.Context, func(), bool) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, false
	}
	s.workers.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(caller)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel(); s.workers.Done() }, true
}
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	s.loops.Wait()
	s.workers.Wait()
}
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *Service) noteWorking(id string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.firstWorking[id]; ok {
		return t
	}
	now := time.Now()
	s.firstWorking[id] = now
	return now
}
func (s *Service) forget(id string) { s.mu.Lock(); delete(s.firstWorking, id); s.mu.Unlock() }
func (s *Service) AgentRunning(caller context.Context, row sessionmodel.Session) bool {
	ctx, done, ok := s.admit(caller)
	if !ok {
		return false
	}
	defer done()
	return s.agentRunning(ctx, row)
}
func (s *Service) agentRunning(ctx context.Context, row sessionmodel.Session) bool {
	if ctx.Err() != nil {
		return false
	}
	switch row.Provider {
	case "claude", "codex":
		return s.manager.IsLive(row.ID)
	}
	h := s.manager.LiveHandle(row.ID)
	if h == nil || h.PID() <= 0 {
		return false
	}
	pid := uint32(h.PID())
	return NestedAgentAlive(row, &pid, sessionnested.ProcessTable(ctx))
}
func (s *Service) SweepSession(caller context.Context, id string) bool {
	ctx, done, ok := s.admit(caller)
	if !ok {
		return false
	}
	defer done()
	return s.sweepSession(ctx, id)
}
func (s *Service) SweepAll(caller context.Context) bool {
	ctx, done, ok := s.admit(caller)
	if !ok {
		return false
	}
	defer done()
	return s.sweepAll(ctx)
}
func (s *Service) sweepAll(ctx context.Context) bool {
	pending, e := s.activity.PendingNudges(ctx, nil)
	if e != nil {
		slog.Warn("nudge sweep: query failed", "error", e)
		return true
	}
	seen := map[string]bool{}
	ids := []string{}
	for _, p := range pending {
		if !seen[p.SessionID] {
			seen[p.SessionID] = true
			ids = append(ids, p.SessionID)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		s.sweepSession(ctx, id)
	}
	return len(pending) > 0
}
func (s *Service) sweepSession(ctx context.Context, id string) bool {
	pending, e := s.activity.PendingNudges(ctx, &id)
	if e != nil {
		slog.Warn("nudge sweep: query failed", "session", id, "error", e)
		return true
	}
	if len(pending) == 0 {
		return false
	}
	s.deliver(ctx, id, pending)
	return true
}
func nudgeDue(status sessionmodel.Status, p activityrepo.PendingNudge, workingSince, now time.Time) bool {
	switch status {
	case sessionmodel.Idle:
		return true
	case sessionmodel.Running, sessionmodel.Working:
		wall, e := chronotime.FromTime(now)
		return e == nil && wall.Sub(p.CreatedAt).NumSeconds() >= int64(MaxDefer/time.Second) && now.Sub(workingSince) >= MaxDefer
	default:
		return false
	}
}
func tuiReady(h *pty.Handle) bool {
	return !h.HasExited() && h.Uptime() >= UptimeFloor && len(h.Scrollback(1)) > 0 && h.LastOutputAge() >= TUISettle
}
func approvalPending(h *pty.Handle, provider string) bool {
	screen := cases.Lower(language.Und).String(textutil.StripANSIBytes(h.ScreenSnapshot()))
	return len(promptguard.DetectApproval(provider, screen)) > 0 || LooksLikePermissionPrompt(screen)
}
func (s *Service) deliver(ctx context.Context, id string, pending []activityrepo.PendingNudge) {
	row, e := s.manager.Get(ctx, id)
	if e != nil || !Nudgeable(row) {
		return
	}
	h := s.manager.LiveHandle(id)
	if h == nil || !s.agentRunning(ctx, row) || !tuiReady(h) || approvalPending(h, row.Provider) {
		return
	}
	var workingSince time.Time
	if row.Status == sessionmodel.Working || row.Status == sessionmodel.Running {
		workingSince = s.noteWorking(id)
	}
	now := time.Now()
	delivered := false
	for _, p := range pending {
		if ctx.Err() != nil {
			return
		}
		if !nudgeDue(row.Status, p, workingSince, now) {
			continue
		}
		claimed, e := s.activity.ClaimNudge(ctx, p.TaskID)
		if e != nil {
			slog.Warn("nudge sweep: claim failed", "session", id, "error", e)
			return
		}
		if !claimed {
			continue
		}
		var description *string
		if p.Description != nil {
			v := SanitizePromptText(*p.Description)
			description = &v
		}
		if e = s.manager.SubmitText(ctx, id, NudgeText(SanitizePromptText(p.Title), description)); e != nil {
			slog.Warn("nudge sweep: submit failed", "session", id, "error", e)
			// Once claimed, failed/cancelled delivery must restore the pending bit even
			// when shutdown cancelled this worker's original context.
			_ = s.activity.UnclaimNudge(context.WithoutCancel(ctx), p.TaskID)
			return
		}
		delivered = true
		trail, appendError := s.activity.AppendTrail(ctx, activityrepo.NewTrail{SessionID: id, WorkspaceID: row.WorkspaceID, Source: activitymodel.TrailSourceOtto, Kind: activitymodel.TrailKindTask, Level: activitymodel.TrailLevelInfo, Summary: "Board task sent to agent: " + textutil.ClipChars(strings.TrimSpace(p.Title), 120)})
		if appendError == nil {
			_, _ = s.events.Publish(events.TrailAppended{SessionID: id, WorkspaceID: row.WorkspaceID, Event: trail})
		}
		timer := time.NewTimer(400 * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return
		}
	}
	if delivered {
		if tasks, e := s.activity.ListTasks(ctx, id); e == nil {
			_, _ = s.events.Publish(events.TasksUpdated{WorkspaceID: row.WorkspaceID, SessionID: id, Tasks: tasks})
		}
	}
}

// ScheduleSession owns the HTTP task-creation kick before starting its worker.
// Request cancellation cannot abandon an accepted sweep; Close cancels and
// joins it through the same admission boundary as direct sweeps.
func (s *Service) ScheduleSession(id string) bool {
	ctx, done, ok := s.admit(s.ctx)
	if !ok {
		return false
	}
	go func() { defer done(); s.sweepSession(ctx, id) }()
	return true
}
