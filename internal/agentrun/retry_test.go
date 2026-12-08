package agentrun

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceRetryUserAndTransientBudgetsCloseSettledSlots(t *testing.T) {
	q := &RetryQueue{}
	var states []SlotState
	ctl := NewSlotControl(q, nil, 2, func(_ Slot, s SlotState) { states = append(states, s) })
	ctl.MaxAutoRetries = 1
	ctl.Transient = func(e error) bool { return e.Error() == "session vanished" }
	calls := 0
	out, e := Attempts(context.Background(), Slot{Kind: SummarizerSlot}, ctl, func(context.Context) (int, error) {
		n := calls
		calls++
		switch n {
		case 0:
			if e := q.Request(SummarizerRetryIndex); e != nil {
				t.Fatal(e)
			}
			return 0, errors.New("killed for retry")
		case 1:
			return 0, errors.New("session vanished")
		default:
			return 42, nil
		}
	})
	if e != nil || out != 42 || calls != 3 {
		t.Fatal(out, e, calls)
	}
	kinds := []SlotStateKind{}
	for _, s := range states {
		kinds = append(kinds, s.Kind)
	}
	if !reflect.DeepEqual(kinds, []SlotStateKind{SlotRetrying, SlotRetrying, SlotDone}) || states[0].Error != nil || states[1].Error == nil {
		t.Fatal(states)
	}
	if !errors.Is(q.Request(SummarizerRetryIndex), ErrRetryClosed) {
		t.Fatal("settled retry accepted")
	}
}
func TestSourceRetryCapsAndWaitingCancellation(t *testing.T) {
	q := &RetryQueue{}
	var states []SlotState
	ctl := NewSlotControl(q, nil, 1, func(_ Slot, s SlotState) { states = append(states, s) })
	if e := q.Request(4); e != nil {
		t.Fatal(e)
	}
	calls := 0
	_, e := Attempts(context.Background(), Slot{Kind: ReviewerSlot, Index: 4}, ctl, func(context.Context) (int, error) { calls++; return 0, errors.New("boom") })
	if e == nil || e.Cancelled || e.Err.Error() != "boom" || calls != 2 || !q.IsClosed(4) {
		t.Fatal(e, calls)
	}
	canceled := atomic.Bool{}
	ctl = NewSlotControl(&RetryQueue{}, canceled.Load, 3, func(_ Slot, s SlotState) { states = append(states, s) })
	ctl.Wait = RetryUntilCancelled
	ctl.Poll = 5 * time.Millisecond
	states = nil
	failed := make(chan struct{})
	ctl.OnState = func(_ Slot, s SlotState) {
		states = append(states, s)
		if s.Kind == SlotFailed {
			close(failed)
		}
	}
	done := make(chan *SlotFailure, 1)
	go func() {
		_, e := Attempts(context.Background(), Slot{Kind: ReviewerSlot, Index: 7}, ctl, func(context.Context) (int, error) { return 0, errors.New("boom") })
		done <- e
	}()
	<-failed
	canceled.Store(true)
	failure := <-done
	if failure == nil || !failure.Cancelled || len(states) != 2 || states[0].Kind != SlotFailed || states[1].Kind != SlotCancelled {
		t.Fatal(failure, states)
	}
}
func TestSourceRetryOnlyRequestedWriterRunsAgain(t *testing.T) {
	var mu sync.Mutex
	states := map[Slot][]SlotState{}
	q := &RetryQueue{}
	ctl := NewSlotControl(q, nil, 2, func(slot Slot, s SlotState) { mu.Lock(); states[slot] = append(states[slot], s); mu.Unlock() })
	ctl.Wait = RetryWhileOpen
	ctl.Poll = time.Millisecond
	open := atomic.Bool{}
	open.Store(true)
	ctl.WhileOpen = func(Slot) bool { return open.Load() }
	failed := make(chan struct{})
	ctl.OnState = func(slot Slot, s SlotState) {
		mu.Lock()
		states[slot] = append(states[slot], s)
		mu.Unlock()
		if slot.Index == 1 && s.Kind == SlotFailed {
			close(failed)
		}
	}
	calls := [2]atomic.Int32{}
	slots := []Reviewer[int]{func(context.Context) (int, error) {
		calls[0].Add(1)
		<-failed
		if e := q.Request(1); e != nil {
			t.Error(e)
		}
		for !q.IsClosed(1) {
			time.Sleep(time.Millisecond)
		}
		open.Store(false)
		return 10, nil
	}, func(context.Context) (int, error) {
		if calls[1].Add(1) == 1 {
			return 0, errors.New("session vanished")
		}
		return 20, nil
	}}
	out := RunSlots(context.Background(), slots, ctl)
	if out == nil || len(out) != 2 || calls[0].Load() != 1 || calls[1].Load() != 2 || !q.IsClosed(0) || !q.IsClosed(1) {
		t.Fatal(out, calls[0].Load(), calls[1].Load())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	if !reflect.DeepEqual(out, []IndexedResult[int]{{Index: 0, Value: 10}, {Index: 1, Value: 20}}) {
		t.Fatal(out)
	}
	healthy := states[Slot{Kind: ReviewerSlot, Index: 0}]
	if len(healthy) != 1 || healthy[0].Kind != SlotDone {
		t.Fatal(healthy)
	}
	state := states[Slot{Kind: ReviewerSlot, Index: 1}]
	if len(state) != 3 || state[0].Kind != SlotFailed || state[1].Kind != SlotRetrying || state[2].Kind != SlotDone || state[0].Error == nil || state[0].Error.Error() != "session vanished" {
		t.Fatal(state)
	}
}
func TestSourceRetryClosedStageStillSummarizesSurvivorsAndFallback(t *testing.T) {
	q := &RetryQueue{}
	ctl := NewSlotControl(q, nil, 2, nil)
	ctl.Wait = RetryWhileOpen
	ctl.WhileOpen = func(Slot) bool { return false }
	out := RunSlots(context.Background(), []Reviewer[int]{func(context.Context) (int, error) { return 3, nil }, func(context.Context) (int, error) { return 0, errors.New("auth") }}, ctl)
	if len(out) != 1 || out[0].Index != 0 || out[0].Value != 3 {
		t.Fatal(out)
	}
	summary, cancelled := SummarizeWithRetries(context.Background(), out, ctl, func(_ context.Context, r []IndexedResult[int]) (int, error) {
		if len(r) != 1 || r[0].Index != 0 {
			t.Fatal(r)
		}
		return r[0].Value, nil
	}, func([]IndexedResult[int]) int { return 0 })
	if cancelled || summary.Value != 3 || summary.Error != nil {
		t.Fatal(summary, cancelled)
	}
	ctl = NewSlotControl(&RetryQueue{}, nil, 2, nil)
	summary, cancelled = SummarizeWithRetries(context.Background(), []IndexedResult[int]{{Index: 0, Value: 2}, {Index: 1, Value: 5}}, ctl, func(context.Context, []IndexedResult[int]) (int, error) { return 0, errors.New("rate limited") }, func(r []IndexedResult[int]) int { return r[0].Value + r[1].Value })
	if cancelled || summary.Value != 7 || summary.Error == nil || summary.Error.Error() != "rate limited" {
		t.Fatal(summary, cancelled)
	}
}
