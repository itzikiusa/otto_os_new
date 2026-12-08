package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const schedulerScan = time.Minute
const utilizationEvery = 5 * time.Minute
const utilizationEscalateEvery = 30 * time.Minute

type utilizationCursor struct{ check, escalation *time.Time }
type utilizationState struct {
	mu      sync.Mutex
	cursors map[string]utilizationCursor
}
type Scheduler struct {
	stop   atomic.Bool
	signal context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func (s *Scheduler) CloseContext(ctx context.Context) error {
	s.once.Do(func() { s.stop.Store(true); s.signal() })
	select {
	case <-s.done:
		return nil
	default:
	}
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Scheduler) Close() { _ = s.CloseContext(context.Background()) }
func (h *Host) StartScheduler() (*Scheduler, error) {
	ctx, release, e := h.admitOperation(h.ctx)
	if e != nil {
		return nil, e
	}
	signal, cancel := context.WithCancel(ctx)
	s := &Scheduler{signal: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		defer release()
		defer cancel()
		for {
			if !scheduleMayLaunch(ctx, &s.stop) {
				return
			}
			if e := h.schedulerScan(ctx, &s.stop); e != nil {
				slog.Warn("swarm scheduler tick", "error", e)
			}
			timer := time.NewTimer(schedulerScan)
			select {
			case <-signal.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return s, nil
}
func scheduleMayLaunch(ctx context.Context, stop *atomic.Bool) bool {
	return ctx.Err() == nil && !stop.Load()
}
func (h *Host) SchedulerScan(parent context.Context, stop *atomic.Bool) error {
	if stop == nil {
		return errors.New("swarm scheduler requires explicit stop authority")
	}
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return e
	}
	defer release()
	return h.schedulerScan(ctx, stop)
}
func (h *Host) releaseUnstartedScheduled(ctx context.Context, run, agent, fired string, previous *string) {
	released, e := h.options.Repository.ReleaseUnstartedScheduledOccurrence(context.WithoutCancel(ctx), run, agent, fired, previous)
	if e != nil {
		slog.Warn("swarm scheduler release unstarted occurrence", "run", run, "error", e)
	} else {
		slog.Debug("swarm scheduler unstarted occurrence release", "run", run, "released", released)
	}
}
func (h *Host) dispatchScheduled(run swarmrepo.SwarmRun) bool {
	ctx, release, e := h.admitOperation(h.ctx)
	if e != nil {
		return false
	}
	go func() { defer release(); _ = h.RunTurn(ctx, run) }()
	return true
}
func (h *Host) schedulerScan(ctx context.Context, stop *atomic.Bool) error {
	h.utilizationPass(ctx, stop)
	if !scheduleMayLaunch(ctx, stop) {
		return nil
	}
	now := chronotime.Now()
	agents, e := h.options.Repository.ListScheduledAgents(ctx)
	if e != nil {
		return e
	}
	if !scheduleMayLaunch(ctx, stop) {
		return nil
	}
	for _, agent := range agents {
		if !scheduleMayLaunch(ctx, stop) {
			break
		}
		if agent.Schedule == nil {
			continue
		}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(*agent.Schedule, &fields)
		var enabled bool
		_ = json.Unmarshal(fields["enabled"], &enabled)
		if !enabled || !swarm.ScheduleDue(*agent.Schedule, &agent.CreatedAt, now) {
			continue
		}
		unlock, e := h.options.Control.Operation(ctx, agent.SwarmID)
		if e != nil {
			return e
		}
		halt, e := h.scheduleAgent(ctx, stop, agent, now)
		unlock()
		if e != nil {
			return e
		}
		if halt {
			break
		}
	}
	return nil
}
func (h *Host) scheduleAgent(ctx context.Context, stop *atomic.Bool, agent swarmrepo.SwarmAgent, now chronotime.Time) (bool, error) {
	if !scheduleMayLaunch(ctx, stop) {
		return true, nil
	}
	repo := h.options.Repository
	row, e := repo.GetSwarm(ctx, agent.SwarmID)
	if e != nil {
		slog.Warn("swarm scheduler load swarm", "agent", agent.ID, "error", e)
		return false, nil
	}
	if !swarm.ScheduledTurnOpen(row.Status, row.PauseReason, false) {
		return false, nil
	}
	if blocked, reason := h.BudgetBlocked(ctx, row.WorkspaceID); blocked {
		why := "workspace budget reached"
		if reason != nil {
			why = *reason
		}
		h.pauseForBudget(ctx, row, why)
		return false, nil
	}
	if reason := h.budgetExceeded(ctx, row); reason != nil {
		h.pauseForBudget(ctx, row, *reason)
		return false, nil
	}
	if !swarm.ScheduledTurnOpen(row.Status, row.PauseReason, h.options.Control.AgentUnderVerification(agent.ID)) {
		return false, nil
	}
	cap := parallelCap(row.Config)
	active, e := repo.ActiveRunCount(ctx, row.ID)
	if e != nil {
		slog.Warn("swarm scheduler active run count", "swarm", row.ID, "error", e)
		return false, nil
	}
	if active >= cap {
		return false, nil
	}
	busy, e := repo.AgentHasActiveRun(ctx, agent.ID)
	if e != nil {
		slog.Warn("swarm scheduler active agent check", "agent", agent.ID, "error", e)
		return false, nil
	}
	if !swarm.ScheduleSlotOpen(&active, &busy, cap) {
		return false, nil
	}
	if !scheduleMayLaunch(ctx, stop) {
		return true, nil
	}
	fired := now.RFC3339()
	previous := selectedString(*agent.Schedule, "last_run")
	run, e := repo.ReserveScheduledRun(ctx, swarmrepo.NewRun{SwarmID: row.ID, WorkspaceID: row.WorkspaceID, AgentID: agent.ID, Kind: "scheduled", Trigger: "scheduled"}, *agent.Schedule, fired)
	if e != nil {
		var problem core.Error
		if errors.As(e, &problem) && problem.Kind == core.Conflict {
			slog.Debug("swarm scheduler not scheduled", "swarm", row.ID, "agent", agent.ID, "reason", e)
		} else {
			slog.Warn("swarm scheduler create run", "error", e)
		}
		return false, nil
	}
	if run == nil {
		return false, nil
	}
	if !scheduleMayLaunch(ctx, stop) {
		h.releaseUnstartedScheduled(ctx, run.ID, agent.ID, fired, previous)
		return true, nil
	}
	h.EmitRun(ctx, run.ID)
	if !scheduleMayLaunch(ctx, stop) {
		h.releaseUnstartedScheduled(ctx, run.ID, agent.ID, fired, previous)
		return true, nil
	}
	if !h.dispatchScheduled(*run) {
		h.releaseUnstartedScheduled(context.WithoutCancel(ctx), run.ID, agent.ID, fired, previous)
		return true, nil
	}
	return false, nil
}
func (h *Host) utilizationPass(ctx context.Context, stop *atomic.Bool) {
	h.coordinates.mu.Lock()
	ids := make([]string, 0, len(h.coordinates.live))
	for id := range h.coordinates.live {
		ids = append(ids, id)
	}
	h.coordinates.mu.Unlock()
	now := time.Now()
	for _, id := range ids {
		h.utilization.mu.Lock()
		if h.utilization.cursors == nil {
			h.utilization.cursors = map[string]utilizationCursor{}
		}
		cursor := h.utilization.cursors[id]
		if cursor.check != nil && now.Sub(*cursor.check) < utilizationEvery {
			h.utilization.mu.Unlock()
			continue
		}
		cursor.check = &now
		h.utilization.cursors[id] = cursor
		h.utilization.mu.Unlock()
		if !scheduleMayLaunch(ctx, stop) {
			return
		}
		if e := h.checkUtilization(ctx, id, stop); e != nil {
			slog.Warn("swarm utilization check", "swarm", id, "error", e)
		}
	}
}
func (h *Host) takeEscalationSlot(id string, now time.Time) bool {
	h.utilization.mu.Lock()
	defer h.utilization.mu.Unlock()
	if h.utilization.cursors == nil {
		h.utilization.cursors = map[string]utilizationCursor{}
	}
	cursor := h.utilization.cursors[id]
	if cursor.escalation != nil && now.Sub(*cursor.escalation) < utilizationEscalateEvery {
		return false
	}
	cursor.escalation = &now
	h.utilization.cursors[id] = cursor
	return true
}
func (h *Host) checkUtilization(ctx context.Context, id string, stop *atomic.Bool) error {
	unlock, e := h.options.Control.Operation(ctx, id)
	if e != nil {
		return e
	}
	defer unlock()
	if !scheduleMayLaunch(ctx, stop) {
		return nil
	}
	repo := h.options.Repository
	row, e := repo.GetSwarm(ctx, id)
	if e != nil {
		return e
	}
	if !swarm.ScheduledTurnOpen(row.Status, row.PauseReason, false) {
		return nil
	}
	if blocked, reason := h.BudgetBlocked(ctx, row.WorkspaceID); blocked {
		why := "workspace budget reached"
		if reason != nil {
			why = *reason
		}
		h.pauseForBudget(ctx, row, why)
		return nil
	}
	if reason := h.budgetExceeded(ctx, row); reason != nil {
		h.pauseForBudget(ctx, row, *reason)
		return nil
	}
	cap := parallelCap(row.Config)
	active, e := repo.ActiveRunCount(ctx, row.ID)
	if e != nil {
		return e
	}
	if active >= cap {
		return nil
	}
	agents, e := repo.ListAgents(ctx, row.ID)
	if e != nil {
		return e
	}
	busy, e := repo.BusyAgents(ctx, row.ID)
	if e != nil {
		return e
	}
	verifying := map[string]struct{}{}
	for _, agent := range agents {
		if h.options.Control.AgentUnderVerification(agent.ID) {
			verifying[agent.ID] = struct{}{}
		}
	}
	idle := swarm.IdleAgents(agents, busy, verifying)
	if len(idle) == 0 {
		return nil
	}
	ready, e := repo.ReadyTasks(ctx, row.ID)
	if e != nil {
		return e
	}
	moved := []string{}
	for _, move := range swarm.PlanRebalance(ready, idle, cap, active) {
		task := ready[move.TaskIndex]
		if _, e := repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{AssigneeAgentID: nullablePointer(&move.Agent.ID)}); e != nil {
			slog.Warn("swarm utilization move not saved", "swarm", row.ID, "task", task.ID, "agent", move.Agent.ID, "error", e)
			continue
		}
		h.emitTask(ctx, task.ID)
		moved = append(moved, fmt.Sprintf("“%s” → %s", task.Title, move.Agent.Name))
	}
	if len(moved) > 0 {
		metadata, _ := json.Marshal(struct {
			Event string `json:"event"`
			Moved int    `json:"moved"`
		}{"utilization_rebalance", len(moved)})
		h.SystemPostMeta(ctx, row.ID, nil, nil, "status", fmt.Sprintf("⚖️ Utilization check: %d/%d sessions busy — rebalanced %d ready task(s): %s.", active, cap, len(moved), strings.Join(moved, "; ")), metadata)
		return nil
	}
	if len(ready) > 0 {
		return nil
	}
	tasks, e := repo.ListTasksForSwarm(ctx, row.ID)
	if e != nil {
		return e
	}
	open := 0
	for _, task := range tasks {
		if task.Status != "done" && task.Status != "cancelled" {
			open++
		}
	}
	if open == 0 || !h.takeEscalationSlot(id, time.Now()) {
		return nil
	}
	var leader *swarmrepo.SwarmAgent
	for _, agent := range agents {
		if agent.Status != "active" || !hasReports(agents, agent.ID) {
			continue
		}
		for _, candidate := range idle {
			if candidate.ID == agent.ID {
				copy := agent
				leader = &copy
				break
			}
		}
		if leader != nil {
			break
		}
	}
	if leader == nil || !scheduleMayLaunch(ctx, stop) {
		return nil
	}
	run, e := repo.ReserveRun(ctx, swarmrepo.NewRun{SwarmID: row.ID, WorkspaceID: row.WorkspaceID, AgentID: leader.ID, Kind: "scheduled", Trigger: "utilization"}, false)
	if e != nil {
		return e
	}
	if !scheduleMayLaunch(ctx, stop) {
		return nil
	}
	directive := fmt.Sprintf("UTILIZATION CHECK — the board is under-utilized: %d/%d sessions busy, 0 ready tasks, %d open task(s) stuck (blocked / in review / waiting). You are the manager: use the otto MCP tools to fix it — `swarm_utilization` for the live picture, `swarm_list_projects` + `swarm_list_tasks` to inspect, `swarm_update_task` to unblock, reprioritize, reassign or close stale items, `swarm_create_task` for genuinely missing work, `swarm_run_task` to dispatch, `swarm_stop_run` to kill a wedged run. Get the team back to full capacity, then post a one-paragraph summary with `./otto-post`.", active, cap, open)
	raw, _ := json.Marshal(struct {
		Directive string `json:"directive"`
	}{directive})
	result := json.RawMessage(raw)
	_, _ = repo.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Result: nullablePointer(&result)})
	run.Result = &result
	h.EmitRun(ctx, run.ID)
	metadata, _ := json.Marshal(struct {
		Event   string `json:"event"`
		AgentID string `json:"agent_id"`
	}{"utilization_escalation", leader.ID})
	h.SystemPostMeta(ctx, row.ID, nil, nil, "status", fmt.Sprintf("🕒 Utilization check: %d/%d sessions busy with %d open task(s) and nothing schedulable — waking %s to triage.", active, cap, open, leader.Name), metadata)
	if scheduleMayLaunch(ctx, stop) {
		h.dispatchScheduled(run)
	}
	return nil
}
