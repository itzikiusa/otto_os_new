package vaultdocs

import "otto/internal/agentrun"

func updateReviewerState(run *Run, iteration uint8, index uint, update func(*Reviewer)) {
	for i := range run.Review.Rounds {
		round := &run.Review.Rounds[i]
		if round.Iteration == iteration {
			if index < uint(len(round.Reviewers)) {
				update(&round.Reviewers[index])
			}
			return
		}
	}
}
func resetReviewerForRetry(run *Run, iteration uint8, index uint) {
	updateReviewerState(run, iteration, index, func(r *Reviewer) {
		r.State, r.SessionID, r.Error, r.Findings = "pending", nil, nil, []Finding{}
	})
}
func resetRevisionForRetry(run *Run, iteration uint8) {
	for i := range run.Review.Rounds {
		r := &run.Review.Rounds[i]
		if r.Iteration == iteration {
			r.Revision.State, r.Revision.Error, r.Revision.ChangedPaths = "pending", nil, []string{}
			return
		}
	}
}
func landAuthorState(run *Run, slot agentrun.Slot, state agentrun.SlotState) {
	if slot.Kind == agentrun.ReviewerSlot {
		if slot.Index >= uint(len(run.Agents)) {
			return
		}
		a := &run.Agents[slot.Index]
		switch state.Kind {
		case agentrun.SlotDone:
			a.State = "done"
		case agentrun.SlotRetrying:
			a.State, a.Error = "pending", nil
		case agentrun.SlotFailed:
			a.State = "error"
			e := state.Error.Error()
			a.Error = &e
		case agentrun.SlotCancelled:
			if a.State != "error" {
				a.State = "cancelled"
			}
		}
		return
	}
	switch state.Kind {
	case agentrun.SlotRunning:
		if !IsTerminal(run.State) {
			run.State = "summarizing"
		}
		run.Summarizer.State = "running"
	case agentrun.SlotDone:
		run.Summarizer.State = "done"
	case agentrun.SlotRetrying:
		run.Summarizer.State, run.Summarizer.Error = "pending", nil
	case agentrun.SlotFailed:
		run.Summarizer.State = "error"
		e := state.Error.Error()
		run.Summarizer.Error = &e
	case agentrun.SlotCancelled:
		run.Summarizer.State = "cancelled"
	}
}
func landReviewerState(run *Run, iteration uint8, index uint, state agentrun.SlotState) {
	switch state.Kind {
	case agentrun.SlotRetrying:
		resetReviewerForRetry(run, iteration, index)
	case agentrun.SlotDone:
		updateReviewerState(run, iteration, index, func(r *Reviewer) { r.State = "done" })
	case agentrun.SlotFailed:
		updateReviewerState(run, iteration, index, func(r *Reviewer) { r.State = "error"; e := state.Error.Error(); r.Error, r.Findings = &e, []Finding{} })
	case agentrun.SlotCancelled:
		updateReviewerState(run, iteration, index, func(r *Reviewer) { r.State, r.Error = "cancelled", nil })
	}
}
func landRevisionState(run *Run, iteration uint8, state agentrun.SlotState) {
	switch state.Kind {
	case agentrun.SlotRetrying:
		resetRevisionForRetry(run, iteration)
	case agentrun.SlotFailed:
		if len(run.Review.Rounds) > 0 {
			r := &run.Review.Rounds[len(run.Review.Rounds)-1]
			r.Revision.State = "error"
			e := state.Error.Error()
			r.Revision.Error = &e
		}
	}
}
