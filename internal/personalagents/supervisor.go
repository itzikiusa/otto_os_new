package personalagents

import (
	"context"
	"errors"
	"log/slog"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/personalagentsrepo"
	"time"
)

type supervisorState struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

func (e *Engine) StartSupervisor() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.ctx.Err() != nil {
		return core.Error{Kind: core.Conflict, Detail: "personal-agent engine is stopping"}
	}
	if e.supervisor != nil {
		select {
		case <-e.supervisor.done:
		default:
			return nil
		}
	}
	ctx, cancel := context.WithCancel(e.ctx)
	state := &supervisorState{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	e.supervisor = state
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer close(state.done)
		defer func() {
			if p := recover(); p != nil {
				slog.ErrorContext(ctx, "personal-agent supervisor panicked", "panic", p)
			}
		}()
		for {
			if e.supervisorStopped(ctx) {
				return
			}
			if err := e.tick(ctx); err != nil {
				slog.WarnContext(ctx, "personal-agent scheduler tick failed", "error", err)
			}
			if !engineWait(ctx, time.Minute) {
				return
			}
		}
	}()
	return nil
}
func (e *Engine) StopSupervisor(ctx context.Context) error {
	e.mu.Lock()
	state := e.supervisor
	e.mu.Unlock()
	if state == nil {
		return nil
	}
	state.cancel()
	select {
	case <-state.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (e *Engine) supervisorStopped(supervisor context.Context) bool {
	return e.ctx.Err() != nil || (supervisor != nil && supervisor.Err() != nil)
}

// Tick uses ctx as the supervisor's stop signal, not as an operation-scoped
// request context. The source checks stop after database awaits; a committed
// admission is resolved through its captured generations/stamp, never replayed.
func (e *Engine) Tick(supervisor context.Context) error {
	e.mu.Lock()
	if e.closed || e.ctx.Err() != nil {
		e.mu.Unlock()
		return core.Error{Kind: core.Conflict, Detail: "personal-agent engine is stopping"}
	}
	e.wg.Add(1)
	e.mu.Unlock()
	defer e.wg.Done()
	return e.tick(supervisor)
}
func parseStamp(v *string) *chronotime.Time {
	if v == nil {
		return nil
	}
	t, err := chronotime.ParseRFC3339(*v)
	if err != nil {
		return nil
	}
	return &t
}
func (e *Engine) tick(supervisor context.Context) error {
	if e.supervisorStopped(supervisor) {
		return nil
	}
	dbctx := context.WithoutCancel(e.ctx)
	now := chronotime.Now()
	due, err := e.repo.ListEnabledSchedules(dbctx)
	if err != nil {
		return err
	}
	if e.supervisorStopped(supervisor) {
		return nil
	}
	for _, pair := range due {
		if e.supervisorStopped(supervisor) {
			break
		}
		s, a := cloneSchedule(pair.Schedule), cloneAgent(pair.Agent)
		last := cadence.EffectiveCursor(s.Schedule, parseStamp(s.LastRunAt), parseStamp(s.ArmedAt))
		if !cadence.IsDueSince(s.Schedule, last, parseStamp(&s.CreatedAt), now, cadence.TaskTZ(s.Timezone)) {
			continue
		}
		claim := ClaimIdle(a.ID)
		if claim == nil {
			continue
		}
		if e.supervisorStopped(supervisor) {
			claim.Release()
			break
		}
		e.accepted(func() { defer claim.Release(); e.runAfterSupervisor(a, s, supervisor) })
	}
	e.proactiveTick(supervisor, now)
	return nil
}
func (e *Engine) runAfterSupervisor(a personalagentsrepo.PersonalAgent, s personalagentsrepo.PersonalAgentSchedule, supervisor context.Context) {
	if e.supervisorStopped(supervisor) {
		return
	}
	plan := ForSchedule(s)
	run, registration, err := e.open(context.WithoutCancel(e.ctx), a, &s, "schedule", plan)
	if err != nil {
		slog.WarnContext(e.ctx, "personal-agent scheduled admission failed", "error", err)
		return
	}
	defer registration.release()
	if e.supervisorStopped(supervisor) {
		return
	}
	e.emit(a, run.ID, "running")
	e.complete(a, &s, run.ID, "schedule", nil, plan, registration)
}
func (e *Engine) proactiveTick(supervisor context.Context, now chronotime.Time) {
	if e.supervisorStopped(supervisor) {
		return
	}
	dbctx := context.WithoutCancel(e.ctx)
	agents, err := e.repo.ListProactive(dbctx)
	if err != nil {
		slog.WarnContext(e.ctx, "personal-agent proactive scan failed", "error", err)
		return
	}
	if e.supervisorStopped(supervisor) || len(agents) == 0 {
		return
	}
	ids := make([]string, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.Agent.ID)
	}
	day, _ := chronotime.DeltaSeconds(-86400)
	since, err := now.CheckedAdd(day)
	if err != nil {
		return
	}
	used, err := e.repo.CountProactiveRunsSince(dbctx, ids, since.RFC3339())
	if err != nil {
		slog.WarnContext(e.ctx, "personal-agent proactive budget read failed", "error", err)
		return
	}
	if e.supervisorStopped(supervisor) {
		return
	}
	for start := 0; start < len(agents); start += maxProactiveBatchRows {
		if e.supervisorStopped(supervisor) {
			return
		}
		end := start + maxProactiveBatchRows
		if end > len(agents) {
			end = len(agents)
		}
		batch := agents[start:end]
		chosen := e.planProactiveBatch(supervisor, batch, used, now)
		if e.supervisorStopped(supervisor) {
			return
		}
		for i, pair := range batch {
			if e.supervisorStopped(supervisor) {
				return
			}
			goal := chosen[i]
			if goal == nil {
				continue
			}
			_, err = e.launchProactive(cloneAgent(pair.Agent), *goal, supervisor)
			var problem core.Error
			if err != nil && !(errors.As(err, &problem) && problem.Kind == core.Conflict) {
				slog.WarnContext(e.ctx, "personal-agent proactive launch failed", "error", err)
			}
		}
	}
}

func (e *Engine) planProactiveBatch(supervisor context.Context, batch []personalagentsrepo.ProactiveAgent, used map[string]int64, now chronotime.Time) []*string {
	native := func() []*string {
		out := make([]*string, len(batch))
		for i, pair := range batch {
			out[i] = NextProactiveGoal(pair.Autonomy, used[pair.Agent.ID], now)
		}
		return out
	}
	if e.o.ProactivePlanner == nil || len(batch) == 0 {
		return native()
	}
	inputs := make([]ProactivePlanInput, 0, len(batch))
	indices := make([]int, 0, len(batch))
	for i, pair := range batch {
		if !pair.Autonomy.Proactive.Enabled {
			continue
		}
		inputs = append(inputs, ProactivePlanInput{
			Autonomy: pair.Autonomy,
			Used:     used[pair.Agent.ID],
		})
		indices = append(indices, i)
	}
	if len(inputs) == 0 {
		return make([]*string, len(batch))
	}
	planCtx := e.ctx
	if supervisor != nil {
		planCtx = supervisor
	}
	picked, err := e.o.ProactivePlanner(planCtx, inputs, now)
	if err != nil || len(picked) != len(inputs) {
		return native()
	}
	out := make([]*string, len(batch))
	for j, idx := range indices {
		out[idx] = picked[j]
	}
	return out
}
func (e *Engine) SpawnProactive(ctx context.Context, a personalagentsrepo.PersonalAgent, goal string) (personalagentsrepo.PersonalAgentRun, error) {
	_, release, err := e.begin(ctx)
	if err != nil {
		return personalagentsrepo.PersonalAgentRun{}, err
	}
	defer release()
	return e.launchProactive(cloneAgent(a), goal, nil)
}
func stoppedSupervisorError(detail string) error {
	return core.Error{Kind: core.Conflict, Detail: detail}
}
func (e *Engine) launchProactive(a personalagentsrepo.PersonalAgent, goalID string, supervisor context.Context) (personalagentsrepo.PersonalAgentRun, error) {
	if e.supervisorStopped(supervisor) {
		return personalagentsrepo.PersonalAgentRun{}, stoppedSupervisorError("personal-agent supervisor stopped before launch")
	}
	ctx := context.WithoutCancel(e.ctx)
	cfg, err := e.repo.Autonomy(ctx, a.ID)
	if err != nil {
		return personalagentsrepo.PersonalAgentRun{}, err
	}
	if e.supervisorStopped(supervisor) {
		return personalagentsrepo.PersonalAgentRun{}, stoppedSupervisorError("personal-agent supervisor stopped before launch")
	}
	var goal *personalagentsrepo.StandingGoal
	for _, g := range cfg.Goals {
		if g.ID == goalID {
			copy := g
			goal = &copy
			break
		}
	}
	if goal == nil {
		return personalagentsrepo.PersonalAgentRun{}, core.Error{Kind: core.NotFound, Detail: "standing goal " + goalID}
	}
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
	if e.supervisorStopped(supervisor) {
		return personalagentsrepo.PersonalAgentRun{}, stoppedSupervisorError("personal-agent supervisor stopped before launch")
	}
	plan := Proactive(*goal, cfg.Proactive.MaxMinutes)
	run, registration, err := e.open(ctx, a, nil, "proactive", plan)
	if err != nil {
		return run, err
	}
	if supervisor != nil && e.supervisorStopped(supervisor) {
		registration.release()
		if run.ProactiveStamp != nil {
			_, err = e.repo.ReleaseUnstartedProactiveGoal(ctx, run.ID, a.ID, goalID, *run.ProactiveStamp)
			e.o.Policy.InvalidateAutonomy(a.ID)
			if err != nil {
				slog.WarnContext(e.ctx, "personal-agent release unstarted goal failed", "error", err)
			}
		} else {
			slog.WarnContext(e.ctx, "personal-agent proactive admit returned no stamp claim")
		}
		return run, stoppedSupervisorError("personal-agent supervisor stopped before the session started")
	}
	directive := ProactiveDirective(goal.Text)
	e.emit(a, run.ID, "running")
	e.accepted(func() {
		defer claim.Release()
		defer registration.release()
		e.complete(a, nil, run.ID, "proactive", &directive, plan, registration)
	})
	launched = true
	return run, nil
}
