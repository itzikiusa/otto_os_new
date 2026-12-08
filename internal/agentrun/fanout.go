package agentrun

import (
	"context"
	"fmt"
)

const SummarizerRetryIndex = ^uint(0)

type SlotKind uint8

const (
	ReviewerSlot SlotKind = iota
	SummarizerSlot
)

type Slot struct {
	Kind  SlotKind
	Index uint
}

func (s Slot) RetryIndex() uint {
	if s.Kind == SummarizerSlot {
		return SummarizerRetryIndex
	}
	return s.Index
}

type SlotStateKind uint8

const (
	SlotRunning SlotStateKind = iota
	SlotDone
	SlotFailed
	SlotRetrying
	SlotCancelled
)

type SlotState struct {
	Kind  SlotStateKind
	Error error
}
type IndexedResult[R any] struct {
	Index uint
	Value R
}
type Summary[S any] struct {
	Value S
	Error error
}
type FanoutOutcome[R, S any] struct {
	Reviewers []IndexedResult[R]
	Summary   Summary[S]
}
type Reviewer[R any] func(context.Context) (R, error)

func emitState(onState func(Slot, SlotState), slot Slot, state SlotState) {
	if onState != nil {
		onState(slot, state)
	}
}

// RunFanout preserves source completion ordering and failure isolation. Each
// real reviewer owns its own turn; this function never manufactures one.
func RunFanout[R, S any](ctx context.Context, reviewers []Reviewer[R], quorum int, summarizer func(context.Context, []IndexedResult[R]) (S, error), fallback func([]IndexedResult[R]) S, onState func(Slot, SlotState)) *FanoutOutcome[R, S] {
	return RunFanoutUntil(ctx, reviewers, quorum, nil, summarizer, fallback, onState)
}

// RunFanoutUntil checks the source independent cancellation predicate exactly
// once after every reviewer and state callback settles, before summary/fallback.
// It never maps that flag to reviewer-context cancellation or a late check.
func RunFanoutUntil[R, S any](ctx context.Context, reviewers []Reviewer[R], quorum int, cancelled func() bool, summarizer func(context.Context, []IndexedResult[R]) (S, error), fallback func([]IndexedResult[R]) S, onState func(Slot, SlotState)) *FanoutOutcome[R, S] {
	type settled struct {
		index uint
		value R
		err   error
	}
	completed := make(chan settled, len(reviewers))
	for index, reviewer := range reviewers {
		emitState(onState, Slot{Kind: ReviewerSlot, Index: uint(index)}, SlotState{Kind: SlotRunning})
		go func(index uint, reviewer Reviewer[R]) {
			out := settled{index: index}
			defer func() {
				if p := recover(); p != nil {
					out.err = fmt.Errorf("agent task failed: %v", p)
				}
				completed <- out
			}()
			out.value, out.err = reviewer(ctx)
		}(uint(index), reviewer)
	}
	done := make([]IndexedResult[R], 0, len(reviewers))
	for range reviewers {
		out := <-completed
		slot := Slot{Kind: ReviewerSlot, Index: out.index}
		if out.err != nil {
			emitState(onState, slot, SlotState{Kind: SlotFailed, Error: out.err})
		} else {
			emitState(onState, slot, SlotState{Kind: SlotDone})
			done = append(done, IndexedResult[R]{Index: out.index, Value: out.value})
		}
	}
	canceled := false
	if cancelled != nil {
		canceled = cancelled()
	}
	if ctx.Err() != nil || canceled {
		return nil
	}
	var summary Summary[S]
	if len(done) >= quorum {
		summary = Summarize(ctx, done, summarizer, fallback, onState)
	} else {
		summary = Summary[S]{Value: fallback(done)}
	}
	return &FanoutOutcome[R, S]{Reviewers: done, Summary: summary}
}
func Summarize[R, S any](ctx context.Context, results []IndexedResult[R], summarizer func(context.Context, []IndexedResult[R]) (S, error), fallback func([]IndexedResult[R]) S, onState func(Slot, SlotState)) Summary[S] {
	slot := Slot{Kind: SummarizerSlot}
	emitState(onState, slot, SlotState{Kind: SlotRunning})
	value, e := summarizer(ctx, results)
	if e != nil {
		emitState(onState, slot, SlotState{Kind: SlotFailed, Error: e})
		return Summary[S]{Value: fallback(results), Error: e}
	}
	emitState(onState, slot, SlotState{Kind: SlotDone})
	return Summary[S]{Value: value}
}
