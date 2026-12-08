package agentrun

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
)

func TestSourceFanoutCompletionOrderIsolationAndSummary(t *testing.T) {
	var mu sync.Mutex
	states := map[Slot][]SlotState{}
	record := func(slot Slot, state SlotState) {
		mu.Lock()
		defer mu.Unlock()
		states[slot] = append(states[slot], state)
	}
	releases := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	settled := make(chan uint, 3)
	var reviewers []Reviewer[int]
	for i := range 3 {
		reviewers = append(reviewers, func(ctx context.Context) (int, error) { <-releases[i]; return 1 << i, nil })
	}
	done := make(chan *FanoutOutcome[int, int], 1)
	go func() {
		done <- RunFanout(context.Background(), reviewers, 0, func(_ context.Context, r []IndexedResult[int]) (int, error) {
			total := 0
			for _, v := range r {
				total += v.Value
			}
			return total * 10, nil
		}, func([]IndexedResult[int]) int { return 0 }, func(slot Slot, state SlotState) {
			record(slot, state)
			if slot.Kind == ReviewerSlot && state.Kind == SlotDone {
				settled <- slot.Index
			}
		})
	}()
	for _, i := range []uint{1, 2, 0} {
		close(releases[i])
		if got := <-settled; got != i {
			t.Fatal(got, i)
		}
	}
	out := <-done
	if out == nil || out.Summary.Value != 70 || out.Summary.Error != nil {
		t.Fatal(out)
	}
	order := []uint{}
	for _, v := range out.Reviewers {
		order = append(order, v.Index)
	}
	if !reflect.DeepEqual(order, []uint{1, 2, 0}) {
		t.Fatal(order)
	}
	for i := range uint(3) {
		got := states[Slot{Kind: ReviewerSlot, Index: i}]
		if len(got) != 2 || got[0].Kind != SlotRunning || got[1].Kind != SlotDone {
			t.Fatal(got)
		}
	}
	if got := states[Slot{Kind: SummarizerSlot}]; len(got) != 2 || got[0].Kind != SlotRunning || got[1].Kind != SlotDone {
		t.Fatal(got)
	}
}
func TestSourceFanoutFailedAndPanickingReviewersAreIsolated(t *testing.T) {
	for _, panicSlot := range []bool{false, true} {
		states := map[Slot][]SlotState{}
		var seen []uint
		out := RunFanout(context.Background(), []Reviewer[int]{func(context.Context) (int, error) { return 3, nil }, func(context.Context) (int, error) {
			if panicSlot {
				panic("reviewer crashed")
			}
			return 0, errors.New("auth")
		}}, 0, func(_ context.Context, r []IndexedResult[int]) (int, error) {
			total := 0
			for _, v := range r {
				seen = append(seen, v.Index)
				total += v.Value
			}
			return total, nil
		}, func([]IndexedResult[int]) int { return 0 }, func(s Slot, v SlotState) { states[s] = append(states[s], v) })
		if out.Summary.Value != 3 || !reflect.DeepEqual(seen, []uint{0}) {
			t.Fatal(out, seen)
		}
		failed := states[Slot{Kind: ReviewerSlot, Index: 1}]
		if len(failed) != 2 || failed[0].Kind != SlotRunning || failed[1].Kind != SlotFailed || failed[1].Error == nil {
			t.Fatal(failed)
		}
	}
}
func TestSourceFanoutQuorumFallbackAndSummaryOnlyRetry(t *testing.T) {
	fallback := func(r []IndexedResult[int]) int {
		total := 0
		for _, v := range r {
			total += v.Value
		}
		return total
	}
	sumCalls := 0
	summary := func(context.Context, []IndexedResult[int]) (int, error) {
		sumCalls++
		return 0, errors.New("rate limited")
	}
	states := map[Slot][]SlotState{}
	record := func(s Slot, v SlotState) { states[s] = append(states[s], v) }
	out := RunFanout(context.Background(), []Reviewer[int]{func(context.Context) (int, error) { return 7, nil }, func(context.Context) (int, error) { return 0, errors.New("timeout") }}, 2, summary, fallback, record)
	if out.Summary.Value != 7 || out.Summary.Error != nil || sumCalls != 0 || len(states[Slot{Kind: SummarizerSlot}]) != 0 {
		t.Fatal(out, sumCalls, states)
	}
	out = RunFanout(context.Background(), []Reviewer[int]{func(context.Context) (int, error) { return 2, nil }, func(context.Context) (int, error) { return 5, nil }}, 2, summary, fallback, record)
	if out.Summary.Value != 7 || out.Summary.Error == nil || sumCalls != 1 {
		t.Fatal(out, sumCalls)
	}
	summaryStates := []Slot{}
	retry := Summarize(context.Background(), out.Reviewers, func(_ context.Context, r []IndexedResult[int]) (int, error) { return fallback(r) * 100, nil }, fallback, func(s Slot, _ SlotState) { summaryStates = append(summaryStates, s) })
	if retry.Value != 700 || retry.Error != nil || len(summaryStates) != 2 {
		t.Fatal(retry, summaryStates)
	}
	for _, slot := range summaryStates {
		if slot.Kind != SummarizerSlot {
			t.Fatal("reviewer reran")
		}
	}
	if (Slot{Kind: SummarizerSlot}).RetryIndex() != SummarizerRetryIndex || (Slot{Kind: ReviewerSlot, Index: 3}).RetryIndex() != 3 {
		t.Fatal("retry index")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sumCalls = 0
	stopped := RunFanout(ctx, []Reviewer[int]{func(context.Context) (int, error) { return 1, nil }}, 0, summary, fallback, nil)
	if stopped != nil || sumCalls != 0 {
		t.Fatal(stopped, sumCalls)
	}
}
