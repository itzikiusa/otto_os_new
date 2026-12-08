package automation

import (
	"context"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/core"
	"sync"
	"time"
)

const scheduledScan = 60 * time.Second

// ScheduledSupervisor owns only the source scan loop. Stopping it prevents new
// execution but does not cancel runs already published by ScheduledService.
// The service separately owns every pending admission and accepted worker.
type ScheduledSupervisor struct {
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func (s *ScheduledSupervisor) Close() { s.once.Do(s.cancel); <-s.done }

// StartSupervisor is explicit activation after startup recovery. There is no
// package-init/environment activation and no implicit recovery in this method.
func (s *ScheduledService) StartSupervisor(ctx context.Context) (*ScheduledSupervisor, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, internal("scheduled-task service is closed")
	}
	s.admissions.Add(1)
	s.mu.Unlock()
	life, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	supervisor := &ScheduledSupervisor{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer s.admissions.Done()
		defer close(supervisor.done)
		defer stop()
		defer cancel()
		for {
			if life.Err() != nil {
				return
			}
			s.log("scheduled tasks scheduler tick", s.Tick(life))
			timer := time.NewTimer(scheduledScan)
			select {
			case <-life.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return supervisor, nil
}
func scheduledDue(task ScheduledTask, now chronotime.Time) bool {
	cursor := cadence.EffectiveCursor(task.Schedule, parseTaskTime(task.LastRunAt), parseTaskTime(task.ArmedAt))
	return cadence.IsDueSince(task.Schedule, cursor, parseTaskTime(&task.CreatedAt), now, cadence.TaskTZ(task.Timezone))
}

// Tick performs the source enabled-row scan. It claims synchronously before
// spawning an admission, so overlap with either manual or scheduled work skips
// without spending the occurrence. Database admission is tracked independently
// of the scan's cancellation token, preserving the post-commit stop boundary.
func (s *ScheduledService) Tick(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return internal("scheduled-task service is closed")
	}
	s.admissions.Add(1)
	s.mu.Unlock()
	defer s.admissions.Done()
	scan, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	defer cancel()
	now := chronotime.Now()
	tasks, e := s.o.Tasks.ListEnabled(scan)
	if scan.Err() != nil {
		return nil
	}
	if e != nil {
		return e
	}
	for start := 0; start < len(tasks); start += maxCadenceTaskTickRows {
		if scan.Err() != nil {
			break
		}
		end := start + maxCadenceTaskTickRows
		if end > len(tasks) {
			end = len(tasks)
		}
		batch := tasks[start:end]
		dueFlags := s.planBatchDue(scan, batch, now)
		for i, task := range batch {
			if scan.Err() != nil {
				break
			}
			if !dueFlags[i] {
				continue
			}
			if e := s.schedule(task, ctx); e != nil {
				s.log("scheduled tasks admission", e)
			}
		}
	}
	return nil
}

func (s *ScheduledService) planBatchDue(ctx context.Context, batch []ScheduledTask, now chronotime.Time) []bool {
	out := make([]bool, len(batch))
	if s.o.CadenceTickPlanner != nil && len(batch) > 0 {
		if plans, err := s.o.CadenceTickPlanner(ctx, batch, now); err == nil && len(plans) == len(batch) {
			for i := range plans {
				out[i] = plans[i].Due
			}
			return out
		}
	}
	for i := range batch {
		out[i] = scheduledDue(batch[i], now)
	}
	return out
}
func (s *ScheduledService) schedule(task ScheduledTask, supervisor context.Context) error {
	if e := s.preflight(task); e != nil {
		return e
	}
	captured, e := cloneTask(task)
	if e != nil {
		return e
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil || supervisor.Err() != nil {
		s.mu.Unlock()
		return nil
	}
	if s.recovering {
		s.mu.Unlock()
		return core.Error{Kind: core.Conflict, Detail: "scheduled-task startup recovery is in progress"}
	}
	if s.claims[task.ID] {
		s.mu.Unlock()
		return nil
	}
	s.claims[task.ID] = true
	s.admissions.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.admissions.Done()
		published := false
		defer func() {
			if !published {
				s.mu.Lock()
				delete(s.claims, task.ID)
				s.mu.Unlock()
			}
		}()
		run, e := s.o.Tasks.AdmitRun(s.ctx, captured, "schedule")
		if e != nil {
			s.log("scheduled tasks admission", e)
			return
		}
		// Source run_task_after_supervisor keeps the committed running row when
		// Stop wins this await; no event, process, handoff or cursor is advanced.
		if supervisor.Err() != nil || s.ctx.Err() != nil {
			return
		}
		runCtx, cancel := context.WithCancel(s.ctx)
		control := &scheduledControl{ctx: runCtx, cancel: cancel}
		s.mu.Lock()
		s.controls[run.ID] = control
		s.workers.Add(1)
		s.mu.Unlock()
		published = true
		s.emit(captured, run.ID, "running")
		s.launch(captured, run, "schedule", control, nil)
	}()
	return nil
}
