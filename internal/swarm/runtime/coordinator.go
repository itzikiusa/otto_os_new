package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/keyedlocks"
	"otto/internal/swarmrepo"
	"sync"
	"sync/atomic"
	"time"
)

type coordinatorHandle struct {
	ctx     context.Context
	workCtx context.Context
	cancel  context.CancelFunc
	paused  atomic.Bool
}
type coordinatorState struct {
	mu      sync.Mutex
	live    map[string]*coordinatorHandle
	waiting map[string]map[string]WaitingReason
}
type WaitingReason struct {
	Code   string          `json:"code"`
	Detail string          `json:"detail"`
	Since  chronotime.Time `json:"since"`
}
type waitReason struct{ code, detail string }

var tickLocks = keyedlocks.New[string]()

func (h *Host) CoordinatorCount() int {
	h.coordinates.mu.Lock()
	defer h.coordinates.mu.Unlock()
	return len(h.coordinates.live)
}
func (h *Host) coordinatorGone(id string, handle *coordinatorHandle) {
	h.coordinates.mu.Lock()
	defer h.coordinates.mu.Unlock()
	if h.coordinates.live[id] == handle {
		delete(h.coordinates.live, id)
	}
}
func (h *Host) StartCoordinator(id string) bool {
	ctx, release, e := h.admitOperation(h.ctx)
	if e != nil {
		return false
	}
	workCtx := ctx
	ctx, cancel := context.WithCancel(ctx)
	handle := &coordinatorHandle{ctx: ctx, workCtx: workCtx, cancel: cancel}
	h.coordinates.mu.Lock()
	if h.coordinates.live == nil {
		h.coordinates.live = map[string]*coordinatorHandle{}
	}
	old := h.coordinates.live[id]
	h.coordinates.live[id] = handle
	h.coordinates.mu.Unlock()
	if old != nil {
		old.cancel()
	}
	if e = h.wake.EnsureListener(); e != nil {
		cancel()
		h.coordinatorGone(id, handle)
		release()
		return false
	}
	go func() {
		defer release()
		defer cancel()
		defer h.coordinatorGone(id, handle)
		h.RecoverCompletedResults(workCtx, id)
		if ctx.Err() != nil {
			return
		}
		h.RecoverVerifications(workCtx, id)
		h.coordinatorLoop(id, handle)
	}()
	return true
}
func (h *Host) StopCoordinator(id string) {
	h.coordinates.mu.Lock()
	handle := h.coordinates.live[id]
	delete(h.coordinates.live, id)
	h.coordinates.mu.Unlock()
	if handle != nil {
		handle.cancel()
	}
	sharedFiles.ForgetSwarm(id)
}
func (h *Host) SetPaused(id string, paused bool) {
	h.coordinates.mu.Lock()
	handle := h.coordinates.live[id]
	h.coordinates.mu.Unlock()
	if handle != nil {
		handle.paused.Store(paused)
	}
}
func isNotFound(err error) bool {
	var problem core.Error
	return errors.As(err, &problem) && problem.Kind == core.NotFound
}
func (h *Host) coordinatorLoop(id string, handle *coordinatorHandle) {
	bell, e := h.wake.Register(id)
	if e != nil {
		return
	}
	defer bell.Close()
	for {
		at := time.Now()
		if handle.ctx.Err() != nil {
			return
		}
		if !handle.paused.Load() {
			guard, e := tickLocks.Lock(handle.workCtx, id)
			if e != nil {
				return
			}
			if handle.ctx.Err() != nil {
				guard.Close()
				return
			}
			e = h.Tick(handle.workCtx, id)
			guard.Close()
			if e != nil {
				if handle.ctx.Err() != nil {
					return
				}
				if isNotFound(e) {
					if _, loaded := h.options.Repository.GetSwarm(handle.ctx, id); isNotFound(loaded) {
						return
					}
				}
				slog.Warn("swarm coordinator tick", "swarm", id, "error", e)
			}
		}
		if bell.Wait(handle.ctx, at) {
			return
		}
	}
}
func (h *Host) setWaiting(id string, fresh map[string]waitReason) {
	h.coordinates.mu.Lock()
	defer h.coordinates.mu.Unlock()
	if h.coordinates.waiting == nil {
		h.coordinates.waiting = map[string]map[string]WaitingReason{}
	}
	previous := h.coordinates.waiting[id]
	delete(h.coordinates.waiting, id)
	if len(fresh) == 0 {
		return
	}
	now := chronotime.Now()
	next := make(map[string]WaitingReason, len(fresh))
	for task, reason := range fresh {
		since := now
		if old, ok := previous[task]; ok && old.Code == reason.code {
			since = old.Since
		}
		next[task] = WaitingReason{reason.code, reason.detail, since}
	}
	h.coordinates.waiting[id] = next
}
func (h *Host) WaitingFor(id string) map[string]WaitingReason {
	h.coordinates.mu.Lock()
	defer h.coordinates.mu.Unlock()
	out := map[string]WaitingReason{}
	for task, reason := range h.coordinates.waiting[id] {
		out[task] = reason
	}
	return out
}
func (h *Host) Tick(parent context.Context, id string) error {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return e
	}
	defer release()
	waiting := map[string]waitReason{}
	defer h.setWaiting(id, waiting)
	unlock, e := h.options.Control.Operation(ctx, id)
	if e != nil {
		return e
	}
	defer unlock()
	return h.tickInner(ctx, id, waiting)
}
func parallelCap(raw json.RawMessage) int64 {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	cap := int64(4)
	var parsed int64
	if string(fields["max_parallel_sessions"]) != "null" && json.Unmarshal(fields["max_parallel_sessions"], &parsed) == nil {
		cap = parsed
	}
	return max(int64(1), cap)
}
func hasReports(agents []swarmrepo.SwarmAgent, id string) bool {
	for _, agent := range agents {
		if agent.ReportsTo != nil && *agent.ReportsTo == id {
			return true
		}
	}
	return false
}
func (h *Host) dispatchTurn(run swarmrepo.SwarmRun, task swarmrepo.SwarmTask) bool {
	ctx, release, e := h.admitOperation(h.ctx)
	if e != nil {
		return false
	}
	go func() { defer release(); result := h.RunTurn(ctx, run); h.RouteResult(ctx, run, task, result) }()
	return true
}
func (h *Host) tickInner(ctx context.Context, id string, waiting map[string]waitReason) error {
	repo := h.options.Repository
	row, e := repo.GetSwarm(ctx, id)
	if e != nil {
		return e
	}
	if row.Status != "active" {
		return nil
	}
	if row.PauseReason != nil && *row.PauseReason != "" {
		h.SetPaused(id, true)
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
	var spend *swarmrepo.SwarmSpend
	if row.MaxTotalRuns != nil || row.MaxCostUSD != nil || row.MaxRuntimeSecs != nil {
		value, e := repo.SwarmSpend(ctx, id)
		if e != nil {
			return e
		}
		spend = &value
		execution := row
		execution.MaxTotalRuns = nil
		if reason := swarmBudgetReason(execution, value, chronotime.Now()); reason != nil {
			h.pauseForBudget(ctx, row, *reason)
			return nil
		}
	}
	cap := parallelCap(row.Config)
	active, e := repo.ActiveRunCount(ctx, id)
	if e != nil {
		return e
	}
	if spend != nil && row.MaxTotalRuns != nil && spend.TotalRuns >= *row.MaxTotalRuns {
		if active == 0 {
			pending, e := repo.PendingTaskResults(ctx, id)
			if e != nil {
				return e
			}
			if len(pending) == 0 {
				h.pauseForBudget(ctx, row, fmt.Sprintf("run budget reached (%d/%d runs)", spend.TotalRuns, *row.MaxTotalRuns))
			}
		}
		return nil
	}
	slots := max(int64(0), cap-active)
	if slots <= 0 {
		ready, e := repo.ReadyTasks(ctx, id)
		if e != nil {
			return e
		}
		for _, task := range ready {
			waiting[task.ID] = waitReason{"capacity", fmt.Sprintf("All %d/%d parallel slots are busy", active, cap)}
		}
		return nil
	}
	var projected *int64
	if row.MaxTotalRuns != nil && spend != nil {
		projected = valuePointer(spend.TotalRuns)
	}
	ready, e := repo.ReadyTasks(ctx, id)
	if e != nil {
		return e
	}
	if len(ready) == 0 {
		return nil
	}
	agents, e := repo.ListAgents(ctx, id)
	if e != nil {
		return e
	}
	busy, _ := repo.BusyAgents(ctx, id)
	if busy == nil {
		busy = map[string]struct{}{}
	}
	for i, task := range ready {
		if slots <= 0 {
			for _, left := range ready[i:] {
				waiting[left.ID] = waitReason{"capacity", fmt.Sprintf("All %d/%d parallel slots are busy", cap, cap)}
			}
			break
		}
		if row.MaxTotalRuns != nil && projected != nil && *projected >= *row.MaxTotalRuns {
			for _, left := range ready[i:] {
				waiting[left.ID] = waitReason{"run_budget", fmt.Sprintf("Run budget reached (%d runs)", *row.MaxTotalRuns)}
			}
			break
		}
		agent := pickAgentFrom(agents, task)
		if agent == nil {
			waiting[task.ID] = waitReason{"no_agent_fit", "No available agent fits this task"}
			continue
		}
		if _, ok := busy[agent.ID]; ok {
			waiting[task.ID] = waitReason{"agent_busy", agent.Name + " is busy with another task"}
			continue
		}
		if h.options.Control.AgentUnderVerification(agent.ID) {
			waiting[task.ID] = waitReason{"verifying", agent.Name + "'s branch is being verified"}
			continue
		}
		claimed, e := repo.ClaimTask(ctx, task.ID, &agent.ID)
		if e != nil {
			slog.Warn("swarm claim failed", "task", task.ID, "error", e)
			continue
		}
		if !claimed {
			continue
		}
		kind := "task"
		if hasReports(agents, agent.ID) && !task.Delegated {
			kind = "planning"
		}
		run, e := repo.ReserveRun(ctx, swarmrepo.NewRun{SwarmID: row.ID, WorkspaceID: row.WorkspaceID, ProjectID: &task.ProjectID, TaskID: &task.ID, AgentID: agent.ID, Kind: kind, Trigger: "coordinator"}, false)
		if e != nil {
			slog.Warn("swarm reservation failed; reverting claimed task", "task", task.ID, "error", e)
			_, _ = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("todo")})
			h.emitTask(ctx, task.ID)
			continue
		}
		_, _ = repo.BumpTaskAttempt(ctx, task.ID)
		h.emitTask(ctx, task.ID)
		slots--
		busy[agent.ID] = struct{}{}
		if projected != nil {
			*projected++
		}
		h.EmitRun(ctx, run.ID)
		h.dispatchTurn(run, task)
	}
	return nil
}
func (h *Host) swarmSessionIDs(ctx context.Context, workspace, id string) []string {
	rows, _ := h.options.Manager.ListLiveByMeta(ctx, workspace, nil, "swarm_id", id)
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.ID)
	}
	return out
}
func (h *Host) emitStatus(workspace, id, status string) {
	_, _ = h.options.Events.Publish(events.SwarmStatus{WorkspaceID: workspace, SwarmID: id, Status: status})
}
func (h *Host) stopRunsForPause(ctx context.Context, id string) {
	runs, e := h.options.Repository.StopActiveRunsWithReason(ctx, id, pausedRunReason)
	if e != nil {
		slog.Warn("pause: stopping in-flight runs", "swarm", id, "error", e)
		return
	}
	for _, run := range runs {
		h.runCancels.Signal(run)
		h.EmitRun(ctx, run)
	}
}
func (h *Host) pauseForBudget(ctx context.Context, row swarmrepo.Swarm, reason string) {
	if e := h.options.Repository.PauseSwarmWithReason(ctx, row.ID, reason); e != nil {
		slog.Warn("swarm budget pause was not stored", "swarm", row.ID, "error", e)
		return
	}
	h.SetPaused(row.ID, true)
	h.StopSwarmVerifications(ctx, row.ID)
	h.stopRunsForPause(ctx, row.ID)
	for _, session := range h.swarmSessionIDs(ctx, row.WorkspaceID, row.ID) {
		_ = h.options.Manager.Suspend(ctx, session)
	}
	h.emitStatus(row.WorkspaceID, row.ID, "paused")
	h.SystemPostMeta(ctx, row.ID, nil, nil, "system", "Swarm paused — "+reason+". Raise the budget and resume to continue.", json.RawMessage(`{}`))
	_, _ = h.options.Events.Publish(events.Notice{Level: "warn", Title: "Swarm paused (budget)", Body: fmt.Sprintf("“%s”: %s", row.Name, reason)})
}
