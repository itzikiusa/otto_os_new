package activityruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"strings"
	"sync"
)

type ServiceOptions struct {
	Lifecycle     context.Context
	Store         *state.Store
	Manager       *sessionmanager.Manager
	Events        *events.Bus
	ProofGate     *ProofGate
	Notifications *notifications.Service
}
type Service struct {
	ctx           context.Context
	cancel        context.CancelFunc
	store         *state.Store
	manager       *sessionmanager.Manager
	repo          *activityrepo.Repo
	events        *events.Bus
	proofGate     *ProofGate
	notifications *notifications.Service
	mu            sync.Mutex
	closed        bool
	tasks         sync.WaitGroup
	once          sync.Once
	done          chan struct{}
}

func NewService(o ServiceOptions) (*Service, error) {
	if o.Lifecycle == nil || o.Store == nil || o.Manager == nil || !o.Manager.UsesStore(o.Store) || !o.Manager.UsesEvents(o.Events) || !o.Manager.ActivityRepository().UsesStore(o.Store) || o.ProofGate == nil || !o.ProofGate.UsesStore(o.Store) || !o.ProofGate.UsesEvents(o.Events) || !o.ProofGate.Available() || o.Notifications == nil || !o.Notifications.UsesStore(o.Store) || !o.Notifications.UsesEvents(o.Events) {
		return nil, errors.New("activity requires actual lifetime and same state/manager/activity/events/ProofGate/notifications")
	}
	if e := o.Lifecycle.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(o.Lifecycle)
	return &Service{ctx: ctx, cancel: cancel, store: o.Store, manager: o.Manager, repo: o.Manager.ActivityRepository(), events: o.Events, proofGate: o.ProofGate, notifications: o.Notifications, done: make(chan struct{})}, nil
}
func (s *Service) UsesStore(store *state.Store) bool {
	return s != nil && store != nil && s.store == store && s.manager.UsesStore(store) && s.repo.UsesStore(store)
}
func (s *Service) UsesManager(m *sessionmanager.Manager) bool {
	return s != nil && m != nil && s.manager == m
}
func (s *Service) begin(ctx context.Context) (context.Context, func(), error) {
	if s == nil || ctx == nil {
		return nil, nil, errors.New("activity requires owner/context")
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "activity service shutting down"}
	}
	s.tasks.Add(1)
	s.mu.Unlock()
	call, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() { defer close(done); cancel() })
	finish := func() {
		if !stop() {
			<-done
		}
		cancel()
		s.tasks.Done()
	}
	return call, finish, nil
}
func (s *Service) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("activity Close requires context")
	}
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.cancel()
		s.mu.Unlock()
		go func() { s.tasks.Wait(); close(s.done) }()
	})
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ReplaceTasks is the manual PUT behavior: persist/broadcast and proof edge,
// without the ingest-only transition trail or tasks-done notification.
func (s *Service) ReplaceTasks(ctx context.Context, session sessionmodel.Session, tasks []activityrepo.NewTask) ([]activitymodel.AgentTask, error) {
	call, finish, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer finish()
	prior, _ := s.repo.ListTasks(call, session.ID)
	rows, e := s.manager.ReplaceActivityTasks(call, session.ID, session.WorkspaceID, tasks)
	if e == nil && !allTasksDone(prior) && allTasksDone(rows) {
		s.queueProof(session)
	}
	return rows, e
}
func (s *Service) queueProof(session sessionmodel.Session) {
	if e := s.proofGate.QueueSession(session); e != nil {
		slog.Debug("activity proof admission failed", "error", e)
	}
}
func (s *Service) ingestSession(ctx context.Context, id, token string) *sessionmodel.Session {
	if !s.manager.VerifyIngestToken(id, token) {
		return nil
	}
	v, e := s.manager.Get(ctx, id)
	if e != nil {
		return nil
	}
	return &v
}
func (s *Service) appendDraft(ctx context.Context, session sessionmodel.Session, d trailDraft) {
	var detail *json.RawMessage
	if d.HasDetail {
		b, e := orderedjson.Marshal(CapTrailDetail(d.Detail))
		if e != nil {
			return
		}
		raw := json.RawMessage(b)
		detail = &raw
	}
	_, _ = s.manager.AppendActivityTrail(ctx, activityrepo.NewTrail{SessionID: session.ID, WorkspaceID: session.WorkspaceID, Source: d.Source, Kind: d.Kind, Level: d.Level, Summary: d.Summary, Detail: detail})
}
func (s *Service) transition(ctx context.Context, session sessionmodel.Session, prior, now []activitymodel.AgentTask) {
	if summary := taskTransitionSummary(prior, now); summary != nil {
		s.appendDraft(ctx, session, trailDraft{Source: activitymodel.TrailSourceAgent, Kind: activitymodel.TrailKindTask, Level: activitymodel.TrailLevelInfo, Summary: *summary})
	}
}
func (s *Service) IngestClaude(ctx context.Context, id, token string, payload any) {
	call, finish, e := s.begin(ctx)
	if e != nil {
		return
	}
	defer finish()
	session := s.ingestSession(call, id, token)
	if session == nil {
		return
	}
	norm := normalizeClaude(payload)
	if norm.Tasks != nil {
		prior, _ := s.repo.ListTasks(call, id)
		updated, e := s.manager.ReplaceActivityTasks(call, id, session.WorkspaceID, *norm.Tasks)
		if e == nil {
			s.transition(call, *session, prior, updated)
			if !allTasksDone(prior) && allTasksDone(updated) {
				suffix := "s"
				if len(updated) == 1 {
					suffix = ""
				}
				s.notify(call, *session, events.NoticeSeverityInfo, "Agent finished its tasks", fmt.Sprintf("%s · %d task%s complete", session.Title, len(updated), suffix), "tasks_done")
				s.queueProof(*session)
			}
		}
	}
	if norm.TaskOp != nil {
		prior, _ := s.repo.ListTasks(call, id)
		op := norm.TaskOp
		updated, e := s.manager.UpsertActivityTask(call, id, session.WorkspaceID, op.ExtID, op.Title, op.Status)
		if e == nil {
			s.transition(call, *session, prior, updated)
			if !allTasksDone(prior) && allTasksDone(updated) {
				s.queueProof(*session)
			}
		}
	}
	if norm.Trail != nil {
		s.appendDraft(call, *session, *norm.Trail)
	}
	if activityString(payload, "hook_event_name") == "Notification" && !activityBackground(*session) {
		msg, ok := activityGet(payload, "message").(string)
		if !ok {
			msg = "Agent is waiting"
		}
		// An idle reminder is not a new permission/question. Use the hook's
		// discriminator as well as the legacy wording (which can change or be
		// absent), leaving genuine blocked-input notifications immediate.
		if activityString(payload, "notification_type") != "idle_prompt" && !containsWaitingInputASCII(msg) {
			s.notifyWaiting(call, *session, msg)
		}
	}
}
func (s *Service) IngestCodex(ctx context.Context, id, token string, payload any) {
	call, finish, e := s.begin(ctx)
	if e != nil {
		return
	}
	defer finish()
	session := s.ingestSession(call, id, token)
	if session == nil {
		return
	}
	if draft := normalizeCodex(payload); draft != nil {
		s.appendDraft(call, *session, *draft)
	}
}

// This is monitor.rs's exact 13-source notice blacklist. It intentionally
// differs from the broader sidebar/background-source catalog in core.
var noticeBackgroundSources = [...]string{"channel", "insights", "workflow", "review", "skilleval", "skillreview", "product-analysis", "swarm", "canvas_assist", "mockup_assist", "db_assist", "browser_summarize", "assistant"}

func activityBackground(s sessionmodel.Session) bool {
	var meta map[string]json.RawMessage
	if json.Unmarshal(s.Meta, &meta) != nil {
		return false
	}
	var source string
	if json.Unmarshal(meta["source"], &source) != nil {
		return false
	}
	for _, v := range noticeBackgroundSources {
		if v == source {
			return true
		}
	}
	return false
}
func attentionWanted(s sessionmodel.Session) bool {
	return s.Kind == sessionmodel.Agent && s.Provider != "shell" && !activityBackground(s)
}
func containsWaitingInputASCII(s string) bool {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return strings.Contains(string(b), "waiting for your input")
}
func (s *Service) notifyWaiting(ctx context.Context, session sessionmodel.Session, msg string) {
	_, _ = s.events.Publish(events.SessionAttention{SessionID: session.ID, WorkspaceID: session.WorkspaceID, Reason: "prompt"})
	s.notify(ctx, session, events.NoticeSeverityWarn, "Agent needs attention", session.Title+" · "+activityClip(msg, 160), "waiting")
}
func (s *Service) notify(ctx context.Context, session sessionmodel.Session, severity events.NoticeSeverity, title, body, key string) {
	settings, e := s.notifications.Repo().GetSettings(ctx)
	if e != nil {
		slog.Warn("session notice: read settings", "error", e)
		return
	}
	if !settings.SessionEvents {
		return
	}
	source := "session:" + session.ID + ":" + key
	_, _ = s.notifications.Create(ctx, notifications.NewNotice{Kind: events.NoticeKindSession, Severity: severity, Title: title, Body: body, SourceKey: &source, Action: &events.NoticeAction{Kind: events.NoticeActionOpenSession, SessionID: session.ID}})
}
