package agentrun

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"sync"
	"testing"
)

func TestSourceExactFailedReviewerWithTwoSurvivors(t *testing.T) {
	states := map[Slot][]SlotState{}
	var seen []uint
	out := RunFanout(context.Background(), []Reviewer[int]{func(context.Context) (int, error) { return 1, nil }, func(context.Context) (int, error) { return 0, errors.New("auth") }, func(context.Context) (int, error) { return 4, nil }}, 0, func(_ context.Context, r []IndexedResult[int]) (int, error) {
		total := 0
		for _, v := range r {
			seen = append(seen, v.Index)
			total += v.Value
		}
		return total, nil
	}, func([]IndexedResult[int]) int { return 0 }, func(s Slot, v SlotState) { states[s] = append(states[s], v) })
	if out.Summary.Value != 5 {
		t.Fatal(out)
	}
	sort.Slice(seen, func(i, j int) bool { return seen[i] < seen[j] })
	if !reflect.DeepEqual(seen, []uint{0, 2}) {
		t.Fatal(seen)
	}
	failed := states[Slot{Kind: ReviewerSlot, Index: 1}]
	if len(failed) != 2 || failed[0].Kind != SlotRunning || failed[1].Kind != SlotFailed || failed[1].Error == nil || failed[1].Error.Error() != "auth" {
		t.Fatal(failed)
	}
}
func TestSourceExactSummaryFailureCases(t *testing.T) {
	for _, c := range []struct {
		message string
		quorum  int
	}{{"rate limited", 0}, {"exited", 2}} {
		t.Run(c.message, func(t *testing.T) {
			var states []SlotState
			out := RunFanout(context.Background(), []Reviewer[int]{func(context.Context) (int, error) { return 2, nil }, func(context.Context) (int, error) { return 3, nil }}, c.quorum, func(context.Context, []IndexedResult[int]) (int, error) { return 0, errors.New(c.message) }, func(r []IndexedResult[int]) int { return r[0].Value + r[1].Value }, func(s Slot, v SlotState) {
				if s.Kind == SummarizerSlot {
					states = append(states, v)
				}
			})
			if out.Summary.Value != 5 {
				t.Fatal(out)
			}
			if out.Summary.Error == nil || out.Summary.Error.Error() != c.message {
				t.Fatal(out)
			}
			if len(states) != 2 || states[0].Kind != SlotRunning || states[1].Kind != SlotFailed || states[1].Error == nil || states[1].Error.Error() != c.message {
				t.Fatal(states)
			}
		})
	}
}
func TestSourceExactCancellationAndBelowQuorumStates(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		if canceled {
			cancel()
		}
		states := map[Slot][]SlotState{}
		out := RunFanout(ctx, []Reviewer[int]{func(context.Context) (int, error) { return 7, nil }, func(context.Context) (int, error) { return 0, errors.New("timeout") }}, 2, func(context.Context, []IndexedResult[int]) (int, error) {
			t.Fatal("summarizer must not run")
			return 0, nil
		}, func(r []IndexedResult[int]) int { return r[0].Value }, func(s Slot, v SlotState) { states[s] = append(states[s], v) })
		if canceled {
			if out != nil {
				t.Fatal(out)
			}
		} else {
			if out == nil || out.Summary.Value != 7 || out.Summary.Error != nil {
				t.Fatal(out)
			}
			failed := states[Slot{Kind: ReviewerSlot, Index: 1}]
			if len(failed) != 2 || failed[0].Kind != SlotRunning || failed[1].Kind != SlotFailed || failed[1].Error == nil || failed[1].Error.Error() != "timeout" {
				t.Fatal(failed)
			}
		}
		if len(states[Slot{Kind: SummarizerSlot}]) != 0 {
			t.Fatal("unexpected summary state", states)
		}
		cancel()
	}
}
func TestSourceExactSummarizerUserAndAutomaticRetryStates(t *testing.T) {
	q := &RetryQueue{}
	var states []SlotState
	ctl := NewSlotControl(q, nil, 2, func(_ Slot, s SlotState) { states = append(states, s) })
	ctl.MaxAutoRetries = 1
	ctl.Transient = func(e error) bool { return e.Error() == "session vanished" }
	calls := 0
	summary, _ := SummarizeWithRetries(context.Background(), []IndexedResult[int]{{Index: 0, Value: 1}}, ctl, func(context.Context, []IndexedResult[int]) (int, error) {
		n := calls
		calls++
		if n == 0 {
			if e := q.Request(SummarizerRetryIndex); e != nil {
				t.Fatal(e)
			}
		}
		switch n {
		case 0:
			return 0, errors.New("killed for retry")
		case 1:
			return 0, errors.New("session vanished")
		default:
			return 42, nil
		}
	}, func([]IndexedResult[int]) int { return 0 })
	if summary.Value != 42 {
		t.Fatal(summary)
	}
	if calls != 3 {
		t.Fatal(calls)
	}
	if len(states) != 4 || states[0].Kind != SlotRunning || states[1].Kind != SlotRetrying || states[1].Error != nil || states[2].Kind != SlotRetrying || states[2].Error == nil || states[2].Error.Error() != "session vanished" || states[3].Kind != SlotDone {
		t.Fatal(states)
	}
	if !errors.Is(q.Request(SummarizerRetryIndex), ErrRetryClosed) {
		t.Fatal("settled retry accepted")
	}
}
func TestSourceExactRetryFailedWriterAndSummaryStates(t *testing.T) {
	var mu sync.Mutex
	states := map[Slot][]SlotState{}
	record := func(slot Slot, state SlotState) {
		mu.Lock()
		defer mu.Unlock()
		states[slot] = append(states[slot], state)
	}
	ctl := NewSlotControl(&RetryQueue{}, nil, 2, record)
	ctl.Wait = RetryWhileOpen
	ctl.WhileOpen = func(Slot) bool { return false }
	done := RunSlots(context.Background(), []Reviewer[int]{func(context.Context) (int, error) { return 3, nil }, func(context.Context) (int, error) { return 0, errors.New("auth") }}, ctl)
	if !reflect.DeepEqual(done, []IndexedResult[int]{{Index: 0, Value: 3}}) {
		t.Fatal(done)
	}
	var seen []uint
	summary, canceled := SummarizeWithRetries(context.Background(), done, ctl, func(_ context.Context, r []IndexedResult[int]) (int, error) {
		total := 0
		for _, v := range r {
			seen = append(seen, v.Index)
			total += v.Value
		}
		return total, nil
	}, func([]IndexedResult[int]) int { return 0 })
	if canceled {
		t.Fatal("canceled")
	}
	if summary.Value != 3 {
		t.Fatal(summary)
	}
	if !reflect.DeepEqual(seen, []uint{0}) {
		t.Fatal(seen)
	}
	failed := states[Slot{Kind: ReviewerSlot, Index: 1}]
	if len(failed) != 1 || failed[0].Kind != SlotFailed || failed[0].Error == nil || failed[0].Error.Error() != "auth" {
		t.Fatal(failed)
	}
	states = map[Slot][]SlotState{}
	ctl = NewSlotControl(&RetryQueue{}, nil, 2, record)
	summary, canceled = SummarizeWithRetries(context.Background(), []IndexedResult[int]{{Index: 0, Value: 2}, {Index: 1, Value: 5}}, ctl, func(context.Context, []IndexedResult[int]) (int, error) { return 0, errors.New("rate limited") }, func(r []IndexedResult[int]) int { return r[0].Value + r[1].Value })
	if canceled {
		t.Fatal("canceled")
	}
	if summary.Value != 7 {
		t.Fatal(summary)
	}
	if summary.Error == nil || summary.Error.Error() != "rate limited" {
		t.Fatal(summary)
	}
	summaryStates := states[Slot{Kind: SummarizerSlot}]
	if len(summaryStates) != 2 || summaryStates[0].Kind != SlotRunning || summaryStates[1].Kind != SlotFailed || summaryStates[1].Error == nil || summaryStates[1].Error.Error() != "rate limited" {
		t.Fatal(summaryStates)
	}
}
