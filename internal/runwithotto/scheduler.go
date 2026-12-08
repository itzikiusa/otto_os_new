package runwithotto

import (
	"context"
	"sync"
	"time"
)

// RecoverInterrupted settles the previous daemon lifetime before new work is
// admitted. Only stages containing lost live agents fail; resumable states stay.
func (r *Runtime) RecoverInterrupted(ctx context.Context) error {
	ctx, done, err := r.admit(ctx)
	if err != nil {
		return err
	}
	defer done()
	runs, err := r.o.Service.repo.ListInterrupted(ctx)
	if err != nil {
		return err
	}
	for _, run := range runs {
		changed, err := r.o.Service.repo.SetError(ctx, run.ID, "interrupted by daemon restart")
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		failed := string(StatusFailed)
		_, _ = r.o.Service.repo.AddEvent(ctx, NewEvent{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: "stage_error", Status: &failed, Message: "Interrupted by a daemon restart (live work was lost). The branch's commits are preserved; relaunch to continue."})
		run.Status = StatusFailed
		r.emit(run)
		if fresh, err := r.o.Service.repo.Get(ctx, run.ID); err == nil {
			r.project(ctx, fresh)
		}
	}
	return nil
}

// Supervisor owns a read-only resumption scan and its cancellation/join. Stop
// does not cancel stages already admitted by the Runtime, matching the source.
type Supervisor struct {
	cancel context.CancelFunc
	done   <-chan struct{}
	once   sync.Once
}

func (s *Supervisor) Close() { s.once.Do(s.cancel); <-s.done }
func (r *Runtime) StartSupervisor() (*Supervisor, error) {
	ctx, done, err := r.admit(r.ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	finished := make(chan struct{})
	s := &Supervisor{cancel: cancel, done: finished}
	go func() { defer close(finished); defer done(); defer cancel(); r.supervise(ctx) }()
	return s, nil
}
func (r *Runtime) supervise(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		r.redriveResumable(ctx)
		timer := time.NewTimer(30 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func (r *Runtime) redriveResumable(ctx context.Context) {
	defer r.retireCompletedOwnership(ctx)
	runs, err := r.o.Service.repo.ListResumable(ctx)
	if err != nil {
		return
	}
	for _, run := range runs {
		if ctx.Err() != nil {
			return
		}
		// The scan cancellation is checked again inside the spawned task. Accepted
		// stages keep the Runtime's own lifetime and concrete cleanup ownership.
		r.mu.Lock()
		if r.closed || r.ctx.Err() != nil || ctx.Err() != nil {
			r.mu.Unlock()
			return
		}
		r.wg.Add(1)
		r.mu.Unlock()
		go func(id string) {
			defer r.wg.Done()
			if ctx.Err() == nil {
				r.Advance(r.ctx, id)
			}
		}(run.ID)
	}
}
