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

const localDebugFrameSelectionBudget = 10 * time.Second

func (c *localDebugController) SelectFrame(wait context.Context, actor auth.Context, id string, threadID, frameID *int64) (localDebugSnapshot, error) {
	s, err := c.find(wait, actor, id)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	return s.selectFrame(wait, threadID, frameID)
}

func (s *localDebugSession) selectFrame(wait context.Context, threadID, frameID *int64) (localDebugSnapshot, error) {
	if threadID == nil && frameID == nil {
		return localDebugSnapshot{}, invalidDebugSelection()
	}
	s.mu.Lock()
	if err := wait.Err(); err != nil {
		s.mu.Unlock()
		return localDebugSnapshot{}, err
	}
	stop, stopCtx := s.snapshot.Stop, s.stopContext
	if !s.currentPausedGeneration(stop.StopSeq) || s.resumeContext != nil || s.frameSelectionInFlight != nil {
		s.mu.Unlock()
		return localDebugSnapshot{}, core.Error{Kind: core.Conflict, Detail: "frame selection requires the current paused stop"}
	}
	if threadID == nil {
		threadID = stop.ActiveThread
	}
	if threadID == nil || *threadID <= 0 {
		s.mu.Unlock()
		return localDebugSnapshot{}, invalidDebugSelection()
	}
	thread := *threadID
	switchThread := stop.ActiveThread == nil || *stop.ActiveThread != thread
	var frame idedap.Frame
	var rawFrame int64
	if switchThread {
		if frameID != nil || !slices.ContainsFunc(stop.Threads, func(t idedap.Thread) bool { return t.ID == thread }) {
			s.mu.Unlock()
			return localDebugSnapshot{}, invalidDebugSelection()
		}
	} else {
		selected := idedap.TopSourceFrame(stop.StackFrames)
		if frameID != nil {
			i := slices.IndexFunc(stop.StackFrames, func(f idedap.Frame) bool { return f.ID == *frameID })
			selected = nil
			if i >= 0 {
				selected = &stop.StackFrames[i]
			}
		}
		if selected == nil {
			s.mu.Unlock()
			return localDebugSnapshot{}, invalidDebugSelection()
		}
		raw, ok := s.frameIDs[selected.ID]
		if !ok {
			s.mu.Unlock()
			return localDebugSnapshot{}, invalidDebugSelection()
		}
		frame, rawFrame = *selected, raw
	}

	ctx, cancel := context.WithTimeout(stopCtx, localDebugFrameSelectionBudget)
	stopWaiter := context.AfterFunc(wait, cancel)
	s.frameSelectionInFlight = ctx
	// Await releases a canceled request, but Send can still be inside a
	// blocking stdio write. A stuck transport needs its existing Stop owner.
	fence := time.AfterFunc(localDebugFrameSelectionBudget+time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.frameSelectionInFlight == ctx && !s.exited {
			s.requestStopLocked(core.Error{Kind: core.Upstream, Detail: "DAP transport stalled during frame selection"})
		}
	})
	type result struct {
		snapshot localDebugSnapshot
		err      error
	}
	done := make(chan result, 1)
	s.tasks.Go(func() {
		defer cancel()
		defer stopWaiter()
		defer fence.Stop()
		stop, err := s.readSelectedFrame(ctx, stop, thread, switchThread, frame, rawFrame)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.frameSelectionInFlight = nil
		if waitErr := wait.Err(); waitErr != nil {
			err = waitErr
		} else if s.stopContext != stopCtx || !s.currentPausedGeneration(stop.StopSeq) || s.resumeContext != nil {
			err = expiredDebugSelection(context.Canceled)
		} else if ctx.Err() != nil {
			err = expiredDebugSelection(ctx.Err())
		}
		if err != nil {
			done <- result{err: err}
			return
		}
		if switchThread {
			s.assignFrameIDsLocked(&stop)
		}
		s.publishStopProjectionLocked(stop)
		done <- result{snapshot: s.snapshot}
	})
	s.mu.Unlock()
	select {
	case <-wait.Done():
		return localDebugSnapshot{}, wait.Err()
	case outcome := <-done:
		return outcome.snapshot, outcome.err
	case <-ctx.Done():
		// Completion cancels its context after sending the result.
		select {
		case outcome := <-done:
			return outcome.snapshot, outcome.err
		default:
			if err := wait.Err(); err != nil {
				return localDebugSnapshot{}, err
			}
			return localDebugSnapshot{}, expiredDebugSelection(ctx.Err())
		}
	}
}

func invalidDebugSelection() error {
	return core.Error{Kind: core.Invalid, Detail: "frame selection requires a thread and frame from the current stop"}
}

func expiredDebugSelection(cause error) error {
	if errors.Is(cause, context.DeadlineExceeded) {
		return core.Error{Kind: core.Upstream, Detail: "DAP frame selection timed out"}
	}
	return core.Error{Kind: core.Conflict, Detail: "stop changed while selecting a frame"}
}

func (s *localDebugSession) readSelectedFrame(ctx context.Context, stop idedap.Stop, thread int64, switchThread bool, frame idedap.Frame, rawFrame int64) (idedap.Stop, error) {
	if switchThread {
		frames, err := s.peer.StackFrames(ctx, thread)
		if err != nil {
			return stop, debugSelectionReadError(err)
		}
		top := idedap.TopSourceFrame(frames)
		if top == nil {
			return stop, invalidDebugSelection()
		}
		frame, rawFrame = *top, top.ID
		stop.ActiveThread = &thread
		stop.StackFrames = frames
		stop.PausedFile, stop.PausedLine = frame.Path, &frame.Line
	}
	scopes, err := s.peer.FrameScopes(ctx, rawFrame)
	if err != nil {
		return stop, debugSelectionReadError(err)
	}
	stop.ActiveFrame = &frame.ID
	stop.SelectedFrameFile, stop.SelectedFrameLine = frame.Path, &frame.Line
	stop.Scopes = scopes
	return stop, nil
}

func debugSelectionReadError(err error) error {
	detail := "DAP frame selection failed: " + err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		detail = "DAP frame selection timed out"
	}
	return core.Error{Kind: core.Upstream, Detail: detail}
}

// Delve reuses frame handles after resume. Publish session-owned handles so a
// delayed frame click cannot refer to a different frame in the next stop.
func (s *localDebugSession) assignFrameIDsLocked(stop *idedap.Stop) {
	s.frameIDs = make(map[int64]int64, len(stop.StackFrames))
	rawActive := stop.ActiveFrame
	stop.ActiveFrame = nil
	for i := range stop.StackFrames {
		frame := &stop.StackFrames[i]
		raw := frame.ID
		active := rawActive != nil && raw == *rawActive
		if active {
			rawActive = nil
		}
		s.nextFrameID++
		frame.ID = s.nextFrameID
		s.frameIDs[frame.ID] = raw
		if active {
			stop.ActiveFrame = &frame.ID
		}
	}
}
