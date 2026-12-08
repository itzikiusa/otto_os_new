package recap

import (
	"context"
	"encoding/json"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/rooms/session/engines"
	"strconv"
)

// QueueSummary owns its real asynchronous inference. The parent is the host
// service lifetime, not the HTTP request lifetime. No provider callback exists.
func (s *Store) QueueSummary(parent context.Context, id, owner string) error {
	s.jobsMu.Lock()
	if s.closed {
		s.jobsMu.Unlock()
		return core.Error{Kind: core.Conflict, Detail: "Recap store closed"}
	}
	s.jobs.Add(1)
	s.jobsMu.Unlock()
	transferred := false
	defer func() {
		if !transferred {
			s.jobs.Done()
		}
	}()
	a, e := s.GetSummary(id, owner)
	if e != nil {
		return e
	}
	select {
	case s.Summary <- struct{}{}:
	default:
		return core.Error{Kind: core.Conflict, Detail: "Local processing is busy; retry shortly"}
	}
	permitTransferred := false
	defer func() {
		if !permitTransferred {
			<-s.Summary
		}
	}()
	events, e := a.SummaryEvents()
	if e != nil {
		return e
	}
	images, e := a.RepresentativeImages(events)
	if e != nil {
		return e
	}
	var through uint64
	if len(events) > 0 {
		if object, ok := events[len(events)-1].(*orderedjson.Object); ok {
			if value, ok := object.Get("seq"); ok {
				if n, ok := value.(json.Number); ok {
					through, _ = strconv.ParseUint(string(n), 10, 64)
				}
			}
		}
	}
	a.mu.Lock()
	a.state.summaryGeneration++
	generation := a.state.summaryGeneration
	a.state.metadata.SummaryStatus = SummaryRunning
	a.state.metadata.SummaryError = nil
	e = a.saveLocked()
	a.mu.Unlock()
	if e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(s.jobsCtx)
	stop := context.AfterFunc(parent, cancel)
	go func() {
		defer s.jobs.Done()
		defer func() { <-s.Summary }()
		defer cancel()
		defer stop()
		draft, e := engines.Summarize(ctx, events, images)
		if ctx.Err() != nil {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.state.summaryGeneration != generation {
			return
		}
		if e == nil {
			d := Draft{Overview: draft.Overview, Decisions: draft.Decisions, Actions: draft.Actions, OpenQuestions: draft.OpenQuestions, Coverage: draft.Coverage, SourceEventIDs: draft.SourceEventIDs}
			e = a.draftLocked(d)
			if e == nil {
				a.state.metadata.SummaryStatus = SummaryReady
				a.state.metadata.SummaryThroughSeq = &through
			}
		}
		if e != nil {
			a.state.metadata.SummaryStatus = SummaryError
			reason := e.Error()
			a.state.metadata.SummaryError = &reason
		}
		_ = a.saveLocked()
	}()
	// Source stores the task abort handle after spawning, independently of its
	// generation check. Do not erase prior summary error/through fields on cancel.
	a.mu.Lock()
	a.state.summaryCancel = cancel
	a.mu.Unlock()
	transferred = true
	permitTransferred = true
	return nil
}
func (s *Store) CancelSummary(id, owner string) error {
	a, e := s.Get(id, owner)
	if e != nil {
		return e
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.summaryGeneration++
	if a.state.summaryCancel != nil {
		a.state.summaryCancel()
		a.state.summaryCancel = nil
	}
	a.state.metadata.SummaryStatus = SummaryCancelled
	return a.saveLocked()
}
func (s *Store) Close(ctx context.Context) error {
	s.jobsMu.Lock()
	if !s.closed {
		s.closed = true
		s.jobsCancel()
		go func() { s.jobs.Wait(); close(s.jobsDone) }()
	}
	done := s.jobsDone
	s.jobsMu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}
