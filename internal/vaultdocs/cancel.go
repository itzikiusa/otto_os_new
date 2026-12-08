package vaultdocs

import (
	"context"
	"otto/internal/auth"
	"otto/internal/identity"
)

func (s *Service) CancelRun(ctx context.Context, u identity.User, id string) error {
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
	sids := []string{}
	capture := func(state string, sid *string) {
		if retryNeedsTermination(state) && sid != nil {
			sids = append(sids, *sid)
		}
	}
	for _, a := range entry.run.Agents {
		capture(a.State, a.SessionID)
	}
	capture(entry.run.Summarizer.State, entry.run.Summarizer.SessionID)
	if n := len(entry.run.Review.Rounds); n > 0 {
		round := entry.run.Review.Rounds[n-1]
		for _, r := range round.Reviewers {
			capture(r.State, r.SessionID)
		}
		capture(round.Revision.State, round.Revision.SessionID)
	}
	s.runsMu.Unlock()
	if e = s.checkRole(ctx, u, ws, auth.Editor); e != nil {
		return e
	}
	entry.cancel.Store(true)
	entry.stop()
	s.withRun(id, func(r *Run) {
		for i := range r.Agents {
			if retryNeedsTermination(r.Agents[i].State) {
				r.Agents[i].State = "cancelled"
			}
		}
		if retryNeedsTermination(r.Summarizer.State) {
			r.Summarizer.State = "cancelled"
		}
		if r.Review.State == "pending" || r.Review.State == "reviewing" || r.Review.State == "revising" {
			r.Review.State = "cancelled"
			r.Review.Outcome = runtimeText("cancelled")
		}
		if n := len(r.Review.Rounds); n > 0 {
			round := &r.Review.Rounds[n-1]
			round.State = "cancelled"
			for i := range round.Reviewers {
				if retryNeedsTermination(round.Reviewers[i].State) {
					round.Reviewers[i].State = "cancelled"
				}
			}
			if retryNeedsTermination(round.Revision.State) {
				round.Revision.State = "cancelled"
			}
		}
	})
	s.finishRun(id, "cancelled", nil)
	s.persist(id)
	for _, sid := range sids {
		target := sid
		if !s.spawn(func() { s.terminateSession(target) }) {
			s.terminateSession(target)
		}
	}
	return nil
}
