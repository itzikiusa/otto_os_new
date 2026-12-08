package agentrun

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

var ErrRetryClosed = errors.New("retry slot closed")

type RetryQueue struct {
	mu                sync.Mutex
	requested, closed map[uint]bool
}

func (q *RetryQueue) init() {
	if q.requested == nil {
		q.requested = map[uint]bool{}
	}
	if q.closed == nil {
		q.closed = map[uint]bool{}
	}
}
func (q *RetryQueue) Request(key uint) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.init()
	if q.closed[key] {
		return ErrRetryClosed
	}
	q.requested[key] = true
	return nil
}
func (q *RetryQueue) Take(key uint) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	queued := q.requested[key]
	delete(q.requested, key)
	return queued
}
func (q *RetryQueue) Close(key uint) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.init()
	q.closed[key] = true
	delete(q.requested, key)
}
func (q *RetryQueue) IsClosed(key uint) bool { q.mu.Lock(); defer q.mu.Unlock(); return q.closed[key] }
func (q *RetryQueue) IsRequested(key uint) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.requested[key]
}
func (q *RetryQueue) NothingRequested() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.requested) == 0
}

type RetryWait uint8

const (
	RetryNever RetryWait = iota
	RetryUntilCancelled
	RetryWhileOpen
)

type SlotControl struct {
	Retries                        *RetryQueue
	Cancelled                      func() bool
	MaxUserRetries, MaxAutoRetries uint32
	Transient                      func(error) bool
	Wait                           RetryWait
	WhileOpen                      func(Slot) bool
	Poll                           time.Duration
	Key                            func(Slot) uint
	OnState                        func(Slot, SlotState)
}

func NewSlotControl(q *RetryQueue, cancelled func() bool, maxUser uint32, onState func(Slot, SlotState)) *SlotControl {
	return &SlotControl{Retries: q, Cancelled: cancelled, MaxUserRetries: maxUser, Transient: func(error) bool { return false }, Poll: 250 * time.Millisecond, Key: Slot.RetryIndex, OnState: onState}
}

type SlotFailure struct {
	Err       error
	Cancelled bool
}

func (f *SlotFailure) Error() string {
	if f == nil || f.Err == nil {
		return ""
	}
	return f.Err.Error()
}
func (c *SlotControl) cancelled(ctx context.Context) bool {
	return ctx.Err() != nil || c.Cancelled != nil && c.Cancelled()
}
func Attempts[R any](ctx context.Context, slot Slot, ctl *SlotControl, attempt Reviewer[R]) (value R, failure *SlotFailure) {
	key := ctl.Key(slot)
	var user, auto uint32
	defer ctl.Retries.Close(key)
	cancelFailure := func(e error) *SlotFailure { return &SlotFailure{Err: e, Cancelled: true} }
	for {
		if user >= ctl.MaxUserRetries {
			ctl.Retries.Close(key)
		}
		if ctl.cancelled(ctx) {
			return value, cancelFailure(errors.New("cancelled"))
		}
		result, e := attempt(ctx)
		wantRetry := ctl.Retries.Take(key)
		if e == nil {
			emitState(ctl.OnState, slot, SlotState{Kind: SlotDone})
			return result, nil
		}
		if ctl.cancelled(ctx) {
			emitState(ctl.OnState, slot, SlotState{Kind: SlotCancelled})
			return value, cancelFailure(e)
		}
		if wantRetry && user < ctl.MaxUserRetries {
			user++
			emitState(ctl.OnState, slot, SlotState{Kind: SlotRetrying})
			continue
		}
		if auto < ctl.MaxAutoRetries && ctl.Transient != nil && ctl.Transient(e) {
			auto++
			emitState(ctl.OnState, slot, SlotState{Kind: SlotRetrying, Error: e})
			continue
		}
		emitState(ctl.OnState, slot, SlotState{Kind: SlotFailed, Error: e})
		if user >= ctl.MaxUserRetries || ctl.Wait == RetryNever {
			return value, &SlotFailure{Err: e}
		}
		retry := false
		for {
			open := ctl.Wait == RetryUntilCancelled || ctl.Wait == RetryWhileOpen && ctl.WhileOpen != nil && ctl.WhileOpen(slot)
			if ctl.cancelled(ctx) {
				emitState(ctl.OnState, slot, SlotState{Kind: SlotCancelled})
				return value, cancelFailure(errors.New("cancelled"))
			}
			if ctl.Retries.Take(key) {
				retry = true
				break
			}
			if !open {
				return value, &SlotFailure{Err: e}
			}
			if waitTurn(ctx, ctl.Poll) != nil {
				emitState(ctl.OnState, slot, SlotState{Kind: SlotCancelled})
				return value, cancelFailure(errors.New("cancelled"))
			}
		}
		if retry {
			user++
			emitState(ctl.OnState, slot, SlotState{Kind: SlotRetrying})
		}
	}
}
func RunSlots[R any](ctx context.Context, slots []Reviewer[R], ctl *SlotControl) []IndexedResult[R] {
	type settled struct {
		index      uint
		value      R
		failure    *SlotFailure
		panicValue any
	}
	done := make(chan settled, len(slots))
	for i, attempt := range slots {
		go func(index uint, attempt Reviewer[R]) {
			out := settled{index: index}
			defer func() { out.panicValue = recover(); done <- out }()
			out.value, out.failure = Attempts(ctx, Slot{Kind: ReviewerSlot, Index: index}, ctl, attempt)
		}(uint(i), attempt)
	}
	results := []IndexedResult[R]{}
	for range slots {
		out := <-done
		if out.panicValue != nil {
			slot := Slot{Kind: ReviewerSlot, Index: out.index}
			ctl.Retries.Close(ctl.Key(slot))
			emitState(ctl.OnState, slot, SlotState{Kind: SlotFailed, Error: fmt.Errorf("agent task failed: %v", out.panicValue)})
		} else if out.failure == nil {
			results = append(results, IndexedResult[R]{Index: out.index, Value: out.value})
		}
	}
	if ctl.cancelled(ctx) {
		return nil
	}
	return results
}
func SummarizeWithRetries[R, S any](ctx context.Context, results []IndexedResult[R], ctl *SlotControl, summarizer func(context.Context, []IndexedResult[R]) (S, error), fallback func([]IndexedResult[R]) S) (Summary[S], bool) {
	slot := Slot{Kind: SummarizerSlot}
	emitState(ctl.OnState, slot, SlotState{Kind: SlotRunning})
	value, failure := Attempts(ctx, slot, ctl, func(ctx context.Context) (S, error) { return summarizer(ctx, results) })
	if failure != nil {
		return Summary[S]{Value: fallback(results), Error: failure.Err}, failure.Cancelled
	}
	return Summary[S]{Value: value}, false
}
