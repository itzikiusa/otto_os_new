package personalagents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/agentpolicy"
	"otto/internal/agentrun"
	"otto/internal/automation"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/orchestrator"
	"otto/internal/personalagentsrepo"
	"otto/internal/reportdelivery"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/transcript"
	"strings"
	"sync"
	"time"
)

type EngineOptions struct {
	Store            *state.Store
	Manager          *sessionmanager.Manager
	Turns            *agentrun.Service
	Contexts         *contextengine.Engine
	Orchestrator     *orchestrator.Orchestrator
	Delivery         *reportdelivery.Service
	Notices          *automation.RunNotices
	Policy           *agentpolicy.Service
	Events           *events.Bus
	DataDir, Home    string
	LookupEnv        func(string) (string, bool)
	Isolated         bool
	Pool             *RunPool
	DeliveryPlanner  DeliveryPlannerFunc
	ProactivePlanner ProactivePlannerFunc
}
type engineTiming struct{ settleHold time.Duration }
type Engine struct {
	o          EngineOptions
	repo       *personalagentsrepo.Repo
	rooms      *personalagentsrepo.RoomsRepo
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	closed     bool
	wg         sync.WaitGroup
	closeOnce  sync.Once
	done       chan struct{}
	timing     engineTiming
	supervisor *supervisorState
}

func NewEngine(parent context.Context, o EngineOptions) (*Engine, error) {
	if parent == nil || o.Store == nil || o.Manager == nil || o.Turns == nil || o.Contexts == nil || o.Orchestrator == nil || o.Delivery == nil || !o.Delivery.UsesStore(o.Store) || o.Notices == nil || o.Policy == nil || o.Events == nil || o.DataDir == "" || o.Home == "" || o.LookupEnv == nil {
		return nil, errors.New("personal agents: actual shared services, secret-backed delivery, policy, explicit home/data/environment and lifetime required")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	if o.Pool == nil {
		o.Pool = ProcessRunPool(o.LookupEnv)
	}
	ctx, cancel := context.WithCancel(parent)
	return &Engine{o: o, repo: personalagentsrepo.New(o.Store), rooms: personalagentsrepo.NewRooms(o.Store), ctx: ctx, cancel: cancel, done: make(chan struct{}), timing: engineTiming{settleHold: time.Minute}}, nil
}
func (e *Engine) begin(ctx context.Context) (context.Context, func(), error) {
	e.mu.Lock()
	if e.closed || e.ctx.Err() != nil {
		e.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "personal-agent engine is stopping"}
	}
	e.wg.Add(1)
	e.mu.Unlock()
	own, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(e.ctx, cancel)
	return own, func() { stop(); cancel(); e.wg.Done() }, nil
}
func (e *Engine) accepted(work func()) {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer func() {
			if p := recover(); p != nil {
				slog.ErrorContext(e.ctx, "personal-agent task panicked", "panic", p)
			}
		}()
		work()
	}()
}
func (e *Engine) Close(ctx context.Context) error {
	e.closeOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		e.cancel()
		e.mu.Unlock()
		go func() { e.wg.Wait(); close(e.done) }()
	})
	select {
	case <-e.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (e *Engine) AgentDirectory(a personalagentsrepo.PersonalAgent) (string, error) {
	return AgentDirectory(e.o.DataDir, e.o.Home, a)
}
func (e *Engine) emit(a personalagentsrepo.PersonalAgent, id, status string) {
	_, _ = e.o.Events.Publish(events.PersonalAgentRunUpdated{WorkspaceID: a.WorkspaceID, AgentID: a.ID, RunID: id, Status: status})
}
func busyError() error {
	return core.Error{Kind: core.Conflict, Detail: "a run of this agent is already in progress"}
}
func (e *Engine) open(ctx context.Context, a personalagentsrepo.PersonalAgent, schedule *personalagentsrepo.PersonalAgentSchedule, trigger string, plan RunPlan) (personalagentsrepo.PersonalAgentRun, *runCancel, error) {
	id := core.NewID()
	registration := registerRunCancel(id)
	var goal *string
	if plan.Goal != nil {
		goal = &plan.Goal.ID
	}
	run, err := e.repo.AdmitCapturedRun(ctx, id, a, schedule, trigger, plan.Mode, plan.ReadOnly, goal)
	if err != nil {
		registration.release()
		return run, nil, err
	}
	if goal != nil {
		e.o.Policy.InvalidateAutonomy(a.ID)
	}
	return run, registration, nil
}
func (e *Engine) Spawn(ctx context.Context, a personalagentsrepo.PersonalAgent, schedule *personalagentsrepo.PersonalAgentSchedule, trigger string) (personalagentsrepo.PersonalAgentRun, error) {
	return e.spawn(ctx, a, schedule, trigger, nil)
}
func (e *Engine) SpawnDirective(ctx context.Context, a personalagentsrepo.PersonalAgent, directive string) (personalagentsrepo.PersonalAgentRun, error) {
	if strings.TrimSpace(directive) == "" {
		return personalagentsrepo.PersonalAgentRun{}, core.Error{Kind: core.Invalid, Detail: "directive is required"}
	}
	return e.spawn(ctx, a, nil, "manual", &directive)
}
func (e *Engine) spawn(ctx context.Context, a personalagentsrepo.PersonalAgent, schedule *personalagentsrepo.PersonalAgentSchedule, trigger string, directive *string) (personalagentsrepo.PersonalAgentRun, error) {
	a = cloneAgent(a)
	ctx, release, err := e.begin(ctx)
	if err != nil {
		return personalagentsrepo.PersonalAgentRun{}, err
	}
	defer release()
	claim := ClaimIdle(a.ID)
	if claim == nil {
		return personalagentsrepo.PersonalAgentRun{}, busyError()
	}
	launched := false
	defer func() {
		if !launched {
			claim.Release()
		}
	}()
	runs, err := e.repo.ListRuns(ctx, a.ID, 1)
	if err != nil {
		return personalagentsrepo.PersonalAgentRun{}, err
	}
	if len(runs) > 0 && runs[0].Status == "running" {
		return personalagentsrepo.PersonalAgentRun{}, busyError()
	}
	plan := Directed()
	var captured *personalagentsrepo.PersonalAgentSchedule
	if schedule != nil {
		copy := cloneSchedule(*schedule)
		captured = &copy
		plan = ForSchedule(copy)
	}
	run, registration, err := e.open(ctx, a, captured, trigger, plan)
	if err != nil {
		return run, err
	}
	e.emit(a, run.ID, "running")
	e.accepted(func() {
		defer claim.Release()
		defer registration.release()
		e.complete(a, captured, run.ID, trigger, directive, plan, registration)
	})
	launched = true
	return run, nil
}
func engineWait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type execOutcome struct {
	report, summary string
	sessionID       *string
	attempts        int64
}

func (e *Engine) complete(a personalagentsrepo.PersonalAgent, schedule *personalagentsrepo.PersonalAgentSchedule, id, trigger string, directive *string, plan RunPlan, registration *runCancel) {
	text := ""
	if directive != nil {
		text = *directive
	} else if schedule != nil {
		text = schedule.Directive
	}
	if strings.TrimSpace(text) == "" {
		text = "Check in: review your standing instructions and report status."
	}
	ctx, cancel := context.WithCancel(e.ctx)
	stop := context.AfterFunc(registration.ctx, cancel)
	defer stop()
	defer cancel()
	if plan.MaxDuration != nil {
		var capCancel context.CancelFunc
		ctx, capCancel = context.WithTimeout(ctx, *plan.MaxDuration)
		defer capCancel()
	}
	out, err := e.execute(ctx, a, id, text, plan)
	stopped := ctx.Err() != nil
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded) && registration.ctx.Err() == nil && e.ctx.Err() == nil
	registration.release()
	settle := context.WithoutCancel(e.ctx)
	if stopped {
		registration.cancel()
		if run, x := e.repo.GetRun(settle, id); x == nil && run.SessionID != nil {
			if x = e.o.Manager.KillSession(settle, *run.SessionID); x != nil {
				slog.WarnContext(settle, "personal-agent stop: kill session", "error", x)
			}
		}
		status, message := "canceled", "stopped from Otto before it finished"
		if timedOut {
			status, message = "error", "stopped: the proactive run used its time budget"
		}
		if !e.recordFinish(settle, id, personalagentsrepo.FinishAgentRun{Status: status, Error: &message}) {
			return
		}
		e.advanceCursor(settle, schedule, trigger, chronotime.Now())
		e.prune(settle, a.ID)
		e.emit(a, id, status)
		return
	}
	if err != nil {
		msg := err.Error()
		if !e.recordFinish(settle, id, personalagentsrepo.FinishAgentRun{Status: "error", Error: &msg}) {
			return
		}
		e.advanceCursor(settle, schedule, trigger, chronotime.Now())
		e.prune(settle, a.ID)
		e.emit(a, id, "error")
		e.notice(settle, a, &msg, nil)
		return
	}
	e.settleCompleted(settle, a, schedule, id, trigger, plan, out)
}

func (e *Engine) settleCompleted(settle context.Context, a personalagentsrepo.PersonalAgent, schedule *personalagentsrepo.PersonalAgentSchedule, id, trigger string, plan RunPlan, out execOutcome) {
	if cur, x := e.repo.GetRun(settle, id); x == nil && cur.Status != "running" {
		return
	}
	now := chronotime.Now()
	rel := ReportRel(a.ID, now)
	abs := transcript.JoinPath(e.o.DataDir, "personal", rel)
	var path, relative, reportError *string
	if x := e.o.Delivery.WriteReport(e.ctx, abs, out.report); x != nil {
		msg := "The report couldn’t be saved: " + x.Error()
		reportError = &msg
	} else {
		path = &abs
		relative = &rel
	}
	status := "ok"
	if reportError != nil {
		status = "error"
	}
	decision, x := e.planRunDelivery(settle, a, id, plan.Mode, out.report, reportError != nil)
	if x != nil {
		msg := x.Error()
		reportError = &msg
		status = "error"
	}
	hash := decision.ReportHash
	delivered, skipped := false, decision.SkippedDelivery
	var deliveryError *string
	if decision.Deliver && !skipped {
		if cur, ge := e.repo.GetRun(settle, id); ge == nil && cur.Status != "running" {
			if path != nil && (cur.ReportPath == nil || *cur.ReportPath != *path) {
				_ = os.Remove(*path)
			}
			return
		}
		r := e.o.Delivery.Deliver(e.ctx, a.WorkspaceID, a.CreatedBy, a.Name, a.Delivery, out.summary, out.report)
		delivered, deliveryError = r.Delivered, r.Error
	}
	if !e.recordFinish(settle, id, personalagentsrepo.FinishAgentRun{Status: status, Summary: out.summary, ReportPath: path, ReportRel: relative, Error: reportError, Delivered: delivered, DeliveryError: deliveryError, SessionID: out.sessionID, ReportHash: &hash, Attempts: out.attempts, SkippedDelivery: skipped}) {
		if path != nil {
			if cur, x := e.repo.GetRun(settle, id); x == nil && (cur.ReportPath == nil || *cur.ReportPath != *path) {
				_ = os.Remove(*path)
			}
		}
		return
	}
	e.advanceCursor(settle, schedule, trigger, now)
	e.prune(settle, a.ID)
	e.emit(a, id, status)
	e.notice(settle, a, reportError, deliveryError)
}

func (e *Engine) planRunDelivery(ctx context.Context, a personalagentsrepo.PersonalAgent, runID, mode, report string, reportErr bool) (DeliveryDecision, error) {
	prev, err := e.repo.LastOKReportHash(ctx, a.ID, runID)
	if err != nil {
		prev = nil
	}
	if e.o.DeliveryPlanner != nil {
		if decision, derr := e.o.DeliveryPlanner(ctx, DeliveryPlanInput{
			Destination:    a.Delivery,
			Mode:           mode,
			Report:         report,
			PrevReportHash: prev,
			ReportError:    reportErr,
		}); derr == nil {
			return decision, nil
		}
	}
	return nativeDeliveryDecision(a.Delivery, mode, report, prev, reportErr)
}
func (e *Engine) recordFinish(ctx context.Context, id string, f personalagentsrepo.FinishAgentRun) bool {
	var last error
	for i := 0; i < 3; i++ {
		updated, err := e.repo.FinishRunIfRunning(ctx, id, f)
		if err == nil {
			return updated
		}
		last = err
		slog.WarnContext(ctx, "personal agent: finish_run failed", "attempt", i+1, "error", last)
		engineWait(ctx, time.Duration(200*(i+1))*time.Millisecond)
	}
	message := fmt.Sprintf("The run finished but its result couldn’t be saved: %v", last)
	updated, err := e.repo.FinishRunIfRunning(ctx, id, personalagentsrepo.FinishAgentRun{Status: "error", Error: &message})
	if err != nil {
		slog.WarnContext(ctx, "personal agent: minimal finish_run failed too", "error", err)
	}
	return updated
}
func (e *Engine) advanceCursor(ctx context.Context, s *personalagentsrepo.PersonalAgentSchedule, trigger string, now chronotime.Time) {
	if trigger != "schedule" || s == nil {
		return
	}
	var next *string
	if t := cadence.NextRun(s.Schedule, now, cadence.TaskTZ(s.Timezone)); t != nil {
		v := t.RFC3339()
		next = &v
	}
	e.settleCursor(ctx, *s, now.RFC3339(), next)
}
func (e *Engine) settleCursor(ctx context.Context, s personalagentsrepo.PersonalAgentSchedule, stamp string, next *string) {
	for i := 0; i < 5; i++ {
		if _, err := e.repo.SettleCapturedSchedule(ctx, s, stamp, next); err == nil {
			return
		} else {
			slog.WarnContext(ctx, "personal agent: settle schedule failed", "attempt", i+1, "error", err)
		}
		engineWait(ctx, time.Duration(200*(i+1))*time.Millisecond)
	}
	engineWait(ctx, e.timing.settleHold)
	if _, err := e.repo.SettleCapturedSchedule(ctx, s, stamp, next); err != nil {
		slog.WarnContext(ctx, "personal agent: schedule cursor still unset", "error", err)
	}
}
func (e *Engine) prune(ctx context.Context, id string) {
	if old, err := e.repo.PruneRuns(ctx, id, 100); err == nil {
		for _, p := range old {
			_ = os.Remove(p)
		}
	}
}
func (e *Engine) notice(ctx context.Context, a personalagentsrepo.PersonalAgent, runError, deliveryError *string) {
	key := automation.StreakKey("personal_agent", a.ID)
	title, body := "", ""
	if runError != nil {
		title = a.Name + "’s run failed"
		body = *runError
	} else if deliveryError != nil {
		title = a.Name + " couldn’t deliver its report"
		body = *deliveryError
	} else {
		e.o.Notices.Clear(key)
		return
	}
	e.o.Notices.NotifyFailure(ctx, automation.RunNotice{Key: key, Title: title, Body: body, Route: "personal-agents/" + a.ID + "/runs", WorkspaceID: &a.WorkspaceID, UserID: a.CreatedBy, Severity: events.NoticeSeverityError})
}
func cloneOptional(v *string) *string {
	if v == nil {
		return nil
	}
	s := *v
	return &s
}
func cloneAgent(a personalagentsrepo.PersonalAgent) personalagentsrepo.PersonalAgent {
	if a.Delivery != nil {
		a.Delivery = append([]byte{}, a.Delivery...)
	}
	a.CreatedBy = cloneOptional(a.CreatedBy)
	a.ChatSessionID = cloneOptional(a.ChatSessionID)
	return a
}
func cloneSchedule(s personalagentsrepo.PersonalAgentSchedule) personalagentsrepo.PersonalAgentSchedule {
	if s.Schedule != nil {
		s.Schedule = append([]byte{}, s.Schedule...)
	}
	s.LastRunAt = cloneOptional(s.LastRunAt)
	s.NextRunAt = cloneOptional(s.NextRunAt)
	s.ArmedAt = cloneOptional(s.ArmedAt)
	return s
}
