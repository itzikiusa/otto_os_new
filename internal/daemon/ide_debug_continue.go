package daemon

import (
	"context"
	"errors"
	"slices"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/idedap"
)

const localDebugResumeBudget = 15 * time.Second

func (c *localDebugController) Continue(wait context.Context, actor auth.Context, id string, threadID *int64) (localDebugSnapshot, error) {
	return c.resumeDebugExecution(wait, actor, id, threadID, "continue", "Continue")
}

func (c *localDebugController) StepOver(wait context.Context, actor auth.Context, id string, threadID *int64) (localDebugSnapshot, error) {
	return c.resumeDebugExecution(wait, actor, id, threadID, "next", "Step Over")
}

func (c *localDebugController) StepInto(wait context.Context, actor auth.Context, id string, threadID *int64) (localDebugSnapshot, error) {
	return c.resumeDebugExecution(wait, actor, id, threadID, "stepIn", "Step Into")
}

func (c *localDebugController) StepOut(wait context.Context, actor auth.Context, id string, threadID *int64) (localDebugSnapshot, error) {
	return c.resumeDebugExecution(wait, actor, id, threadID, "stepOut", "Step Out")
}

func (c *localDebugController) resumeDebugExecution(wait context.Context, actor auth.Context, id string, threadID *int64, command, action string) (localDebugSnapshot, error) {
	s, err := c.find(wait, actor, id)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	return s.resumeExecution(wait, threadID, command, action)
}

func (s *localDebugSession) resumeExecution(wait context.Context, threadID *int64, command, action string) (localDebugSnapshot, error) {
	s.mu.Lock()
	if err := wait.Err(); err != nil {
		s.mu.Unlock()
		return localDebugSnapshot{}, err
	}
	generation := s.snapshot.StopSeq
	if !s.currentPausedGeneration(generation) || s.resumeContext != nil || s.breakpointEditInFlight {
		s.mu.Unlock()
		return localDebugSnapshot{}, core.Error{Kind: core.Conflict, Detail: action + " requires the current paused stop"}
	}
	if threadID == nil {
		threadID = s.snapshot.ActiveThread
	}
	if threadID == nil || *threadID <= 0 {
		s.mu.Unlock()
		return localDebugSnapshot{}, core.Error{Kind: core.Invalid, Detail: action + " requires a thread from the current stop"}
	}
	thread := *threadID
	active := s.snapshot.ActiveThread
	if (active == nil || *active != thread) && !slices.ContainsFunc(s.snapshot.Threads, func(t idedap.Thread) bool { return t.ID == thread }) {
		s.mu.Unlock()
		return localDebugSnapshot{}, core.Error{Kind: core.Invalid, Detail: action + " requires a thread from the current stop"}
	}
	ctx, cancel := context.WithTimeout(s.stopContext, localDebugResumeBudget)
	s.resumeContext = ctx
	// Send borrows blocking stdio. If acknowledgment remains ambiguous,
	// route the deadline through the existing graceful Stop and hard fence.
	watchdogDone := make(chan struct{})
	stopWatchdog := context.AfterFunc(ctx, func() {
		defer close(watchdogDone)
		s.mu.Lock()
		defer s.mu.Unlock()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && s.resumeContext == ctx && s.currentPausedGeneration(generation) {
			s.requestStopLocked(core.Error{Kind: core.Upstream, Detail: "DAP '" + command + "' timed out"})
		}
	})
	type result struct {
		snapshot localDebugSnapshot
		err      error
	}
	done := make(chan result, 1)
	s.tasks.Go(func() {
		defer cancel()
		defer func() {
			if !stopWatchdog() {
				<-watchdogDone
			}
		}()
		snapshot, err := s.sendResume(ctx, command, generation, thread)
		done <- result{snapshot, err}
	})
	s.mu.Unlock()
	select {
	case <-wait.Done():
		return localDebugSnapshot{}, wait.Err()
	case outcome := <-done:
		return outcome.snapshot, outcome.err
	}
}

func (s *localDebugSession) currentPausedGeneration(generation uint32) bool {
	return s.configured && s.peer != nil && s.stopContext != nil && s.stopContext.Err() == nil && generation != 0 &&
		s.snapshot.State == "paused" && s.snapshot.StopSeq == generation &&
		!s.stopRequested && !s.retiring && !s.exited
}

func (s *localDebugSession) sendResume(ctx context.Context, command string, generation uint32, thread int64) (localDebugSnapshot, error) {
	pending, err := s.peer.Send(ctx, command, map[string]int64{"threadId": thread})
	var response idedap.Message
	if err == nil {
		response, err = pending.Await(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resumeContext = nil
	current := s.currentPausedGeneration(generation)
	if err != nil {
		detail := "DAP adapter closed during '" + command + "'"
		if errors.Is(err, context.DeadlineExceeded) {
			detail = "DAP '" + command + "' timed out"
		}
		failure := core.Error{Kind: core.Upstream, Detail: detail}
		if current {
			// An absent reply does not prove the adapter stayed paused.
			s.requestStopLocked(failure)
		}
		return s.snapshot, failure
	}
	if response.Success == nil || !*response.Success {
		detail := response.Error
		if detail == "" {
			detail = "DAP '" + command + "' failed"
		}
		return s.snapshot, core.Error{Kind: core.Invalid, Detail: detail}
	}
	if current {
		s.clearStopLocked()
		s.snapshot.State = "running"
		s.publishLocked(true)
	}
	return s.snapshot, nil
}
