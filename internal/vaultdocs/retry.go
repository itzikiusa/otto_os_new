package vaultdocs

import (
	"context"
	"fmt"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"time"
)

func retryLimitReached() error {
	return core.Error{Kind: core.Conflict, Detail: "retry limit reached — start a new run"}
}
func retryNeedsTermination(status string) bool { return status == "pending" || status == "running" }
func authorRetryTarget(entry *runEntry, index uint) (*string, bool, error) {
	if entry.retries.IsClosed(index) {
		return nil, false, retryLimitReached()
	}
	if IsTerminal(entry.run.State) {
		return nil, false, core.Error{Kind: core.Conflict, Detail: "run already finished — start a new run instead"}
	}
	if index == agentrun.SummarizerRetryIndex {
		if entry.run.State != "summarizing" || !retryNeedsTermination(entry.run.Summarizer.State) {
			return nil, false, core.Error{Kind: core.Conflict, Detail: "summarizer is not running"}
		}
		return cloneString(entry.run.Summarizer.SessionID), true, nil
	}
	if index >= uint(len(entry.run.Agents)) {
		return nil, false, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("writer %d", index)}
	}
	a := entry.run.Agents[index]
	if retryNeedsTermination(a.State) {
		return cloneString(a.SessionID), true, nil
	}
	if a.State == "error" && entry.run.State == "running" {
		return nil, false, nil
	}
	return nil, false, core.Error{Kind: core.Conflict, Detail: "writer is not retryable — cancel and start a new run"}
}
func activateAuthorRetry(entry *runEntry, index uint) (*string, bool, error) {
	sid, kill, e := authorRetryTarget(entry, index)
	if e != nil {
		return nil, false, e
	}
	if e = entry.retries.Request(index); e != nil {
		return nil, false, retryLimitReached()
	}
	if index == agentrun.SummarizerRetryIndex {
		entry.run.Summarizer.State = "pending"
		entry.run.Summarizer.Error = nil
	} else {
		entry.run.Agents[index].State = "pending"
		entry.run.Agents[index].Error = nil
	}
	return sid, kill, nil
}
func reviewRetryTarget(entry *runEntry, iteration uint8, index *uint) (*string, uint, string, error) {
	fail := func(kind core.Kind, detail string) (*string, uint, string, error) {
		return nil, 0, "", core.Error{Kind: kind, Detail: detail}
	}
	if IsTerminal(entry.run.State) {
		return fail(core.Conflict, "run already finished — start a new run instead")
	}
	if entry.run.Review.CurrentIteration != iteration {
		return fail(core.Conflict, fmt.Sprintf("review round %d is not active", iteration))
	}
	rounds := entry.run.Review.Rounds
	if len(rounds) == 0 || rounds[len(rounds)-1].Iteration != iteration {
		return fail(core.NotFound, fmt.Sprintf("review round %d", iteration))
	}
	round := rounds[len(rounds)-1]
	var sid *string
	var key uint
	var status string
	if index != nil {
		if entry.run.State != "reviewing" {
			return fail(core.Conflict, "reviewers are not running")
		}
		if *index >= uint(len(round.Reviewers)) {
			return fail(core.NotFound, fmt.Sprintf("reviewer %d", *index))
		}
		reviewer := round.Reviewers[*index]
		if !retryNeedsTermination(reviewer.State) && reviewer.State != "error" {
			return fail(core.Conflict, "reviewer is not active or retryable")
		}
		sid = cloneString(reviewer.SessionID)
		key = reviewerRetryKey(iteration, *index)
		status = reviewer.State
	} else {
		if entry.run.State != "revising" || (!retryNeedsTermination(round.Revision.State) && round.Revision.State != "error") {
			return fail(core.Conflict, "revision is not active or retryable")
		}
		sid = cloneString(round.Revision.SessionID)
		key = revisionRetryKey(iteration)
		status = round.Revision.State
	}
	if entry.retries.IsClosed(key) {
		return nil, 0, "", retryLimitReached()
	}
	return sid, key, status, nil
}
func activateReviewRetry(entry *runEntry, iteration uint8, index *uint) (*string, uint, error) {
	sid, key, _, e := reviewRetryTarget(entry, iteration, index)
	if e != nil {
		return nil, 0, e
	}
	if e = entry.retries.Request(key); e != nil {
		return nil, 0, retryLimitReached()
	}
	if index != nil {
		resetReviewerForRetry(&entry.run, iteration, *index)
	} else {
		resetRevisionForRetry(&entry.run, iteration)
	}
	return sid, key, nil
}
func (s *Service) terminateSession(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.manager.Input(ctx, id, []byte{3})
	timer := time.NewTimer(300 * time.Millisecond)
	select {
	case <-timer.C:
	case <-ctx.Done():
		timer.Stop()
		return
	}
	_ = s.manager.Input(ctx, id, []byte{3})
	timer = time.NewTimer(1200 * time.Millisecond)
	select {
	case <-timer.C:
	case <-ctx.Done():
		timer.Stop()
		return
	}
	_ = s.manager.KillSession(ctx, id)
}
func (s *Service) retryAuthor(ctx context.Context, u identity.User, id string, index uint) error {
	done, e := s.admitOperation()
	if e != nil {
		return e
	}
	defer done()
	s.runsMu.Lock()
	entry := s.runs[id]
	if entry == nil {
		s.runsMu.Unlock()
		return docsRunMissing(id)
	}
	ws := entry.run.WorkspaceID
	s.runsMu.Unlock()
	if e = s.checkRole(ctx, u, ws, auth.Editor); e != nil {
		return e
	}
	s.runsMu.Lock()
	entry = s.runs[id]
	if entry == nil {
		s.runsMu.Unlock()
		return docsRunMissing(id)
	}
	sid, kill, e := activateAuthorRetry(entry, index)
	s.runsMu.Unlock()
	if e != nil {
		return e
	}
	s.persist(id)
	if sid != nil && kill {
		target := *sid
		if !s.spawn(func() { s.terminateSession(target) }) {
			s.terminateSession(target)
		}
	}
	return nil
}
func (s *Service) RetryAgent(ctx context.Context, u identity.User, id string, index uint) error {
	return s.retryAuthor(ctx, u, id, index)
}
func (s *Service) RetrySummarizer(ctx context.Context, u identity.User, id string) error {
	return s.retryAuthor(ctx, u, id, agentrun.SummarizerRetryIndex)
}
func (s *Service) retryReview(ctx context.Context, u identity.User, id string, iteration uint8, index *uint) error {
	done, e := s.admitOperation()
	if e != nil {
		return e
	}
	defer done()
	s.runsMu.Lock()
	entry := s.runs[id]
	if entry == nil {
		s.runsMu.Unlock()
		return docsRunMissing(id)
	}
	ws := entry.run.WorkspaceID
	s.runsMu.Unlock()
	if e = s.checkRole(ctx, u, ws, auth.Editor); e != nil {
		return e
	}
	s.runsMu.Lock()
	entry = s.runs[id]
	if entry == nil {
		s.runsMu.Unlock()
		return docsRunMissing(id)
	}
	sid, _, status, e := reviewRetryTarget(entry, iteration, index)
	s.runsMu.Unlock()
	if e != nil {
		return e
	}
	if sid != nil && retryNeedsTermination(status) {
		s.terminateSession(*sid)
	}
	// A final-author retry must not become visible until its old teardown is
	// completely joined; otherwise the delayed old kill can murder the resumed turn.
	s.runsMu.Lock()
	entry = s.runs[id]
	if entry == nil {
		s.runsMu.Unlock()
		return docsRunMissing(id)
	}
	_, _, e = activateReviewRetry(entry, iteration, index)
	s.runsMu.Unlock()
	if e != nil {
		return e
	}
	s.persist(id)
	return nil
}
func (s *Service) RetryReviewer(ctx context.Context, u identity.User, id string, iteration uint8, index uint) error {
	return s.retryReview(ctx, u, id, iteration, &index)
}
func (s *Service) RetryRevision(ctx context.Context, u identity.User, id string, iteration uint8) error {
	return s.retryReview(ctx, u, id, iteration, nil)
}
