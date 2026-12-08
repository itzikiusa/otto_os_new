package daemon

import (
	"context"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/idedap"
)

const localDebugPauseBudget = 5 * time.Second

func (c *localDebugController) Pause(wait context.Context, actor auth.Context, id string, thread *int64) (localDebugSnapshot, error) {
	s, err := c.find(wait, actor, id)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	return s.pause(wait, thread)
}

func (s *localDebugSession) pause(wait context.Context, requested *int64) (localDebugSnapshot, error) {
	if err := wait.Err(); err != nil {
		return localDebugSnapshot{}, err
	}
	s.mu.Lock()
	thread := int64(1)
	if s.snapshot.ActiveThread != nil {
		thread = *s.snapshot.ActiveThread
	}
	if requested != nil {
		thread = *requested
	}
	if thread <= 0 {
		s.mu.Unlock()
		return localDebugSnapshot{}, core.Error{Kind: core.Invalid, Detail: "Pause requires a positive debug thread"}
	}
	if !s.configured || s.peer == nil || s.snapshot.State != "running" ||
		s.stopRequested || s.retiring || s.exited || s.pauseContext != nil {
		s.mu.Unlock()
		return localDebugSnapshot{}, core.Error{Kind: core.Conflict, Detail: "Pause requires the current running session"}
	}
	ctx, cancel := context.WithTimeout(s.life, localDebugPauseBudget)
	s.pauseContext = ctx
	peer, generation := s.peer, s.snapshot.StopSeq
	// A held adapter transport belongs to the debugger session, even if the
	// HTTP waiter has left. Use its existing stop path on a blocked write.
	fence := time.AfterFunc(localDebugPauseBudget+time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.pauseContext == ctx && !s.exited {
			s.requestStopLocked(core.Error{Kind: core.Upstream, Detail: "DAP Pause transport stalled"})
		}
	})
	type result struct {
		snapshot localDebugSnapshot
		err      error
	}
	done := make(chan result, 1)
	s.tasks.Go(func() {
		defer cancel()
		defer fence.Stop()
		pending, err := peer.Send(ctx, "pause", map[string]int64{"threadId": thread})
		var reply idedap.Message
		if err == nil {
			reply, err = pending.Await(ctx)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.pauseContext = nil
		if err != nil {
			failure := core.Error{Kind: core.Upstream, Detail: "DAP Pause did not acknowledge"}
			if !s.exited && s.snapshot.State == "running" && s.snapshot.StopSeq == generation {
				s.requestStopLocked(failure)
			}
			err = failure
		} else if reply.Success == nil || !*reply.Success {
			err = core.Error{Kind: core.Invalid, Detail: "DAP Pause was refused"}
		}
		// The stopped event owns the paused transition. An acknowledgment on
		// its own cannot create a paused state or replace a newer stop.
		done <- result{s.snapshot, err}
	})
	s.mu.Unlock()
	select {
	case <-wait.Done():
		return localDebugSnapshot{}, wait.Err()
	case outcome := <-done:
		return outcome.snapshot, outcome.err
	}
}
