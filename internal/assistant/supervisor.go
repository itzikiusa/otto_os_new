package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/mcprepo"
	"otto/internal/personalagentsrepo"
)

const AssistantTick = 30 * time.Second

// TaskSupervisor owns its scan loop and admitted manual ticks. Cancellation
// aborts cancellable SQL then joins accepted work before the borrowed services
// can close; it never closes shared Memory, Threads, Manager or Store itself.
type TaskSupervisor struct {
	actions         *TaskActions
	files           *Attachments
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	closed, started bool
	wg              sync.WaitGroup
	done            chan struct{}
	closeOnce       sync.Once
}

func NewTaskSupervisor(parent context.Context, actions *TaskActions, files *Attachments) (*TaskSupervisor, error) {
	if parent == nil || actions == nil || files == nil || actions.tasks.threads != files.threads {
		return nil, errors.New("assistant supervisor: parent and same actual task/attachment host required")
	}
	ctx, cancel := context.WithCancel(parent)
	return &TaskSupervisor{actions: actions, files: files, ctx: ctx, cancel: cancel, done: make(chan struct{})}, nil
}
func (s *TaskSupervisor) begin(parent context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "assistant supervisor is stopping"}
	}
	s.wg.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel(); s.wg.Done() }, nil
}
func (s *TaskSupervisor) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return core.Error{Kind: core.Conflict, Detail: "assistant supervisor is stopping"}
	}
	if s.started {
		return nil
	}
	s.started = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			if p := recover(); p != nil {
				slog.Error("assistant supervisor task panicked", "panic", p)
			}
		}()
		for {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed || s.ctx.Err() != nil {
				return
			}
			_ = s.Tick(s.ctx)
			timer := time.NewTimer(AssistantTick)
			select {
			case <-s.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return nil
}
func (s *TaskSupervisor) Close(ctx context.Context) error {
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
func (s *TaskSupervisor) Tick(parent context.Context) error {
	ctx, release, e := s.begin(parent)
	if e != nil {
		return e
	}
	defer release()
	s.fireDueReminders(ctx)
	s.retryOwedFollowups(ctx)
	s.settleDelegations(ctx)
	s.syncMCPApprovals(ctx)
	s.expireIncognito(ctx)
	return ctx.Err()
}
func OwedFollowup(raw json.RawMessage) *string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	var pending bool
	if json.Unmarshal(obj["followup_pending"], &pending) != nil || !pending {
		return nil
	}
	var text string
	if json.Unmarshal(obj["followup"], &text) != nil || strings.TrimSpace(text) == "" {
		return nil
	}
	return &text
}
func resultMap(raw json.RawMessage) map[string]any {
	out := map[string]any{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	_ = decoder.Decode(&out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}
func (s *TaskSupervisor) retryOwedFollowups(ctx context.Context) {
	tasks := s.actions.tasks
	rows, e := tasks.threads.repo.TasksWithPendingFollowup(ctx)
	if e != nil {
		return
	}
	for _, candidate := range rows {
		func() {
			release, e := lockTask(ctx, candidate.ID)
			if e != nil {
				return
			}
			defer release()
			task, e := tasks.threads.repo.GetTaskAny(ctx, candidate.ID)
			if e != nil || task.State != "running" {
				return
			}
			text := OwedFollowup(task.Result)
			if text == nil {
				return
			}
			result := resultMap(task.Result)
			answerSent, _ := result["delegation_answer_sent"].(bool)
			if task.Kind == "delegation" && !answerSent && s.actions.deliverDelegationAnswer(ctx, task.AgentRunID, *text) {
				result["delegation_answer_sent"] = true
			}
			if task.ThreadID == nil {
				result["followup_pending"] = false
				if updated, e := tasks.threads.repo.SetTaskState(ctx, task.ID, "running", nil, wire(result)); e == nil {
					tasks.emitTaskOnly(updated)
				}
				return
			}
			if IsInFlight(*task.ThreadID) {
				if sent, _ := result["delegation_answer_sent"].(bool); sent {
					_, _ = tasks.threads.repo.SetTaskState(ctx, task.ID, "running", nil, wire(result))
				}
				return
			}
			if _, e = tasks.threads.Send(ctx, task.OwnerUserID, *task.ThreadID, SendReq{Text: *text, Origin: stringPointer("app")}, nil); e == nil {
				if id := ExecutionID(*task.ThreadID); id != nil {
					_ = tasks.threads.repo.BindTaskExecution(ctx, task.ID, *id)
				}
				result["followup_pending"] = false
				if updated, e := tasks.threads.repo.SetTaskState(ctx, task.ID, "running", nil, wire(result)); e == nil {
					tasks.emitTaskOnly(updated)
				}
			} else if !threadBusy(e) {
				slog.Warn("assistant follow-up will retry", "task", task.ID, "error", e)
			}
		}()
	}
}
func (s *TaskSupervisor) fireDueReminders(ctx context.Context) {
	tasks := s.actions.tasks
	now := chronotime.Now()
	rows, e := tasks.threads.repo.DueReminders(ctx, now.RFC3339())
	if e != nil {
		slog.Warn("assistant: due reminders", "error", e)
		return
	}
	for _, task := range rows {
		if task.Schedule != nil && !cadence.IsDue(task.Schedule, nil, now, cadence.TaskTZ(task.Timezone)) {
			continue
		}
		delivery, e := tasks.threads.repo.CompleteReminder(ctx, task.ID, now.RFC3339())
		if e != nil {
			slog.Warn("assistant: reminder delivery will retry", "task", task.ID, "error", e)
			continue
		}
		if delivery == nil {
			continue
		}
		if delivery.Turn != nil {
			tasks.threads.emitTurn(task.OwnerUserID, *delivery.Turn, nil)
		}
		notice := delivery.Notice
		owner := delivery.Task.OwnerUserID
		_, _ = tasks.threads.o.Events.Publish(events.Notification{UserID: &owner, Notice: events.NotificationRecord{ID: notice.ID, CreatedAt: notice.CreatedAt, Read: notice.Read, Kind: notice.Kind, Severity: notice.Severity, Title: notice.Title, Body: notice.Body, SourceKey: notice.SourceKey, Action: notice.Action}})
		tasks.emitTaskOnly(delivery.Task)
	}
}
func (s *TaskSupervisor) settleDelegations(ctx context.Context) {
	tasks := s.actions.tasks
	rows, e := tasks.threads.repo.RunningDelegations(ctx)
	if e != nil {
		return
	}
	repo := personalagentsrepo.New(tasks.threads.o.Store)
	for _, candidate := range rows {
		func() {
			release, e := lockTask(ctx, candidate.ID)
			if e != nil {
				return
			}
			defer release()
			task, e := tasks.threads.repo.GetTaskAny(ctx, candidate.ID)
			if e != nil || task.State != "running" || task.AgentRunID == nil {
				return
			}
			run, e := repo.GetRun(ctx, *task.AgentRunID)
			if e != nil {
				var d core.Error
				if errors.As(e, &d) && d.Kind == core.NotFound {
					if done, e := tasks.threads.repo.SetTaskState(ctx, task.ID, "failed", nil, wire(map[string]any{"error": "run was pruned"})); e == nil {
						tasks.emitTaskOnly(done)
					}
				}
				return
			}
			if run.Status == "running" {
				return
			}
			ok := run.Status == "ok"
			name := task.Title
			for strings.HasPrefix(name, "Asked ") {
				name = strings.TrimPrefix(name, "Asked ")
			}
			text := "*" + name + "* finished: " + strings.TrimSpace(run.Summary)
			if !ok {
				message := "unknown error"
				if run.Error != nil {
					message = *run.Error
				}
				text = "*" + name + "* failed: " + message
			}
			if task.ThreadID != nil {
				tasks.threads.systemTurn(ctx, task.OwnerUserID, *task.ThreadID, "delegation", text, wire(map[string]any{"task_id": task.ID, "run_id": run.ID, "status": run.Status}))
			}
			state := "failed"
			if ok {
				state = "done"
			} else if run.Status == "canceled" {
				state = "cancelled"
			}
			if done, e := tasks.threads.repo.SetTaskState(ctx, task.ID, state, nil, wire(map[string]any{"run_id": run.ID, "status": run.Status, "summary": run.Summary, "error": run.Error, "session_id": run.SessionID})); e == nil {
				tasks.emitTaskOnly(done)
			}
		}()
	}
}
func (s *TaskSupervisor) syncMCPApprovals(ctx context.Context) {
	tasks := s.actions.tasks
	rows, e := tasks.threads.repo.OpenApprovals(ctx)
	if e != nil {
		return
	}
	approvals := mcprepo.NewApprovals(tasks.threads.o.Store)
	for _, task := range rows {
		aid := valueString(task.NeedsYou, "mcp_approval_id")
		if aid == nil {
			continue
		}
		row, e := approvals.Get(ctx, *aid)
		if e != nil {
			continue
		}
		switch row.Status {
		case "approved", "denied", "expired":
		default:
			continue
		}
		if done, e := tasks.threads.repo.SetTaskState(ctx, task.ID, "done", json.RawMessage("null"), wire(map[string]any{"decision": row.Status, "reason": row.DecisionNote, "decided_at": row.DecidedAt, "via": "mcp_approvals"})); e == nil {
			tasks.emitTaskOnly(done)
			tasks.emitNeeds(ctx, done)
		}
	}
}
func (s *TaskSupervisor) expireIncognito(ctx context.Context) {
	tasks := s.actions.tasks
	cutoff, e := chronotime.Now().CheckedAdd(chronotime.DeltaFromDuration(-24 * time.Hour))
	if e != nil {
		return
	}
	rows, e := tasks.threads.repo.ExpiredIncognito(ctx, cutoff.RFC3339())
	if e != nil {
		return
	}
	for _, thread := range rows {
		if thread.SessionID != nil {
			_ = tasks.threads.o.Manager.Remove(ctx, *thread.SessionID)
		}
		if _, paths, e := tasks.threads.repo.DeleteThread(ctx, thread.OwnerUserID, thread.ID); e == nil {
			s.files.RemoveFiles(thread.OwnerUserID, paths)
		}
	}
	s.files.SweepOrphans(ctx)
}
