package daemon

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/filesystemhttp"
	"otto/internal/idedap"
)

const localDebugBreakpointBudget = 10 * time.Second

func (c *localDebugController) ReplaceBreakpoints(wait context.Context, actor auth.Context, id string, requested []localDebugBreakpoint) (localDebugSnapshot, error) {
	session, err := c.find(wait, actor, id)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	if len(requested) > 256 {
		return localDebugSnapshot{}, core.Error{Kind: core.Invalid, Detail: "too many debug breakpoints"}
	}
	paths := make([]string, len(requested))
	for i, bp := range requested {
		if bp.Line == 0 {
			return localDebugSnapshot{}, core.Error{Kind: core.Invalid, Detail: "debug breakpoint requires a positive line"}
		}
		paths[i] = bp.Path
	}
	session.mu.Lock()
	generation, root := session.snapshot.StopSeq, session.snapshot.TargetRoot
	paused := session.currentPausedGeneration(generation)
	session.mu.Unlock()
	if !paused {
		return localDebugSnapshot{}, core.Error{Kind: core.Conflict, Detail: "breakpoint changes require the current paused stop"}
	}
	policy, ok := c.authority.(filesystemhttp.IDELocalDebugBreakpointAuthority)
	if !ok {
		return localDebugSnapshot{}, core.Error{Kind: core.Upstream, Detail: "debug breakpoint source authority is unavailable"}
	}
	grant, err := policy.AuthorizeLocalDebugBreakpoints(wait, actor.EffectiveUser, root, paths)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	if grant.Root != root || len(grant.BreakpointPaths) != len(paths) {
		return localDebugSnapshot{}, core.Error{Kind: core.Conflict, Detail: "debug breakpoint project changed before update"}
	}
	next := make([]localDebugBreakpoint, len(requested))
	for i, bp := range requested {
		enabled := bp.Enabled == nil || *bp.Enabled
		next[i] = localDebugBreakpoint{
			Path: grant.BreakpointPaths[i], Line: bp.Line, Enabled: &enabled,
			Condition: cloneDebugText(bp.Condition), HitCondition: cloneDebugText(bp.HitCondition), LogMessage: cloneDebugText(bp.LogMessage),
		}
	}
	return session.replaceBreakpoints(wait, generation, next, grant.Recheck)
}

type localDebugBreakpointUpdate struct {
	path        string
	breakpoints []idedap.DelveBreakpoint
}

func planLocalBreakpointUpdates(previous, next []localDebugBreakpoint) []localDebugBreakpointUpdate {
	type wireGroup struct {
		items []idedap.DelveBreakpoint
		rows  []localDebugBreakpoint
	}
	encode := func(breakpoints []localDebugBreakpoint) map[string]wireGroup {
		groups := make(map[string]wireGroup)
		for _, bp := range breakpoints {
			if bp.Enabled != nil && !*bp.Enabled {
				continue
			}
			group := groups[bp.Path]
			group.items = append(group.items, idedap.DelveBreakpoint{
				Path: bp.Path, Line: bp.Line, Condition: debugText(bp.Condition),
				HitCondition: debugText(bp.HitCondition), LogMessage: debugText(bp.LogMessage),
			})
			group.rows = append(group.rows, bp)
			groups[bp.Path] = group
		}
		return groups
	}
	before, after := encode(previous), encode(next)
	paths := make(map[string]bool, len(before)+len(after))
	for path := range before {
		paths[path] = true
	}
	for path := range after {
		paths[path] = true
	}
	var updates []localDebugBreakpointUpdate
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		old, current := before[path], after[path]
		if slices.Equal(old.items, current.items) {
			index := 0
			for i := range next {
				bp := &next[i]
				if bp.Path == path && (bp.Enabled == nil || *bp.Enabled) {
					bp.Verified, bp.Message = old.rows[index].Verified, old.rows[index].Message
					index++
				}
			}
			continue
		}
		if current.items == nil {
			current.items = []idedap.DelveBreakpoint{} // An explicit empty array clears the file.
		}
		updates = append(updates, localDebugBreakpointUpdate{path: path, breakpoints: current.items})
	}
	return updates
}

func (s *localDebugSession) replaceBreakpoints(wait context.Context, generation uint32, desired []localDebugBreakpoint, recheck func(context.Context) error) (localDebugSnapshot, error) {
	s.mu.Lock()
	if err := wait.Err(); err != nil {
		s.mu.Unlock()
		return localDebugSnapshot{}, err
	}
	if !s.currentPausedGeneration(generation) || s.breakpointEditInFlight || s.resumeContext != nil {
		s.mu.Unlock()
		return localDebugSnapshot{}, core.Error{Kind: core.Conflict, Detail: "paused stop changed or is handling another command"}
	}
	updates := planLocalBreakpointUpdates(s.snapshot.Breakpoints, desired)
	if len(updates) == 0 {
		s.snapshot.Breakpoints = desired
		s.publishLocked(true)
		snapshot := s.snapshot
		s.mu.Unlock()
		return snapshot, nil
	}

	ctx, cancel := context.WithTimeout(s.stopContext, localDebugBreakpointBudget)
	s.breakpointEditInFlight = true
	watchdogDone := make(chan struct{})
	stopWatchdog := context.AfterFunc(ctx, func() {
		defer close(watchdogDone)
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.breakpointEditInFlight || s.stopRequested || s.retiring || s.exited {
			return
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			s.requestStopLocked(core.Error{Kind: core.Upstream, Detail: "DAP breakpoint update timed out"})
		} else if s.snapshot.StopSeq != generation || s.snapshot.State != "paused" {
			s.requestStopLocked(core.Error{Kind: core.Upstream, Detail: "paused stop changed during DAP breakpoint replacement"})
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
		snapshot, err := s.sendBreakpointUpdates(ctx, generation, desired, updates, recheck)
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

func (s *localDebugSession) sendBreakpointUpdates(ctx context.Context, generation uint32, desired []localDebugBreakpoint, updates []localDebugBreakpointUpdate, recheck func(context.Context) error) (localDebugSnapshot, error) {
	var synced idedap.DelveStartupResult
	err := recheck(ctx)
	attempted := false
	if err == nil {
		for _, update := range updates {
			attempted = true
			var pending *idedap.Reply
			pending, err = s.peer.Send(ctx, "setBreakpoints", map[string]any{
				"source": map[string]string{"path": update.path}, "breakpoints": update.breakpoints,
			})
			if err != nil {
				break
			}
			var reply idedap.Message
			reply, err = pending.Await(ctx)
			if err != nil {
				break
			}
			if reply.Success == nil || !*reply.Success {
				err = core.Error{Kind: core.Upstream, Detail: "DAP adapter refused a source breakpoint update"}
				break
			}
			synced.Breakpoints = append(synced.Breakpoints, idedap.DelveBreakpointResult{Path: update.path, Response: reply})
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.breakpointEditInFlight = false
	if !s.currentPausedGeneration(generation) {
		if attempted && !s.exited {
			s.requestStopLocked(core.Error{Kind: core.Upstream, Detail: "paused stop changed during DAP breakpoint replacement"})
		}
		return s.snapshot, core.Error{Kind: core.Conflict, Detail: "paused stop changed while updating breakpoints"}
	}
	if err != nil {
		if attempted {
			// Some files may already have changed. Do not keep running with
			// a snapshot that may disagree with the adapter.
			s.requestStopLocked(core.Error{Kind: core.Upstream, Detail: "DAP breakpoint replacement did not complete"})
		}
		return s.snapshot, err
	}
	s.snapshot.Breakpoints = desired
	s.applyStartupLocked(synced)
	s.publishLocked(true)
	return s.snapshot, nil
}
