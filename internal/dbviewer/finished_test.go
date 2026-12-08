package dbviewer

import (
	"fmt"
	"testing"
	"time"

	"otto/internal/dbdrivers/model"
)

func TestFinishedOutcomesTTLConnectionIsolationAndReplacementAccounting(t *testing.T) {
	store := newFinishedStore()
	now := time.Unix(1, 0)
	result := model.MessageResult("fixture")
	store.park("q", "c", queryOutcome{result: result}, now)
	if store.get("q", "other", now) != nil {
		t.Fatal("cross-connection outcome leak")
	}
	got := store.get("q", "c", now)
	if got == nil || got.outcome.result.Rows[0][0] != "fixture" {
		t.Fatal("missing parked outcome")
	}
	initial := store.total
	store.park("q", "c", queryOutcome{failure: testPtr("fixture error")}, now)
	if store.total != uint64(64+len("fixture error")) || store.total == initial {
		t.Fatal("replacement accounting", store.total)
	}
	if store.get("q", "c", now.Add(10*time.Minute)) != nil || store.total != 0 {
		t.Fatal("expiry boundary retained outcome")
	}
}
func TestFinishedStoreCapsCountAndBytesKeepingNewest(t *testing.T) {
	store := newFinishedStore()
	now := time.Unix(1, 0)
	for i := 0; i < 51; i++ {
		store.park(fmt.Sprint(i), "c", queryOutcome{result: model.EmptyResult()}, now.Add(time.Duration(i)*time.Second))
	}
	if len(store.entries) != 50 || store.get("50", "c", now.Add(time.Minute)) == nil {
		t.Fatal("count cap or newest missing")
	}
	if store.get("0", "c", now.Add(time.Minute)) != nil {
		t.Fatal("oldest count entry retained")
	}
	// Large column metadata estimates exercise the real 128 MiB budget while
	// sharing an immutable fixture slice; no giant payload allocation is needed.
	large := model.EmptyResult()
	large.Columns = make([]model.Column, 200000)
	store = newFinishedStore()
	for i := 0; i < 20; i++ {
		store.park(fmt.Sprint(i), "c", queryOutcome{result: large}, now.Add(time.Duration(i)*time.Second))
	}
	if store.total > 128*1024*1024 || len(store.entries) >= 20 || store.get("19", "c", now.Add(time.Minute)) == nil {
		t.Fatal("byte budget not enforced", store.total, len(store.entries))
	}
}
func TestFinishedOutcomeCopiesReturnedCellsAndNestedResults(t *testing.T) {
	original := model.EmptyResult()
	original.Rows = [][]any{{map[string]any{"field": []any{"original"}}}}
	original.MoreResults = []model.QueryResult{model.MessageResult("nested")}
	store := newFinishedStore()
	now := time.Unix(1, 0)
	store.park("q", "c", queryOutcome{result: original}, now)
	copy := store.get("q", "c", now)
	copy.outcome.result.Rows[0][0].(map[string]any)["field"].([]any)[0] = "changed"
	copy.outcome.result.MoreResults[0].Rows[0][0] = "changed"
	again := store.get("q", "c", now)
	if again.outcome.result.Rows[0][0].(map[string]any)["field"].([]any)[0] != "original" || again.outcome.result.MoreResults[0].Rows[0][0] != "nested" {
		t.Fatal("status caller mutated retained outcome")
	}
}

func TestFinishedEmptyErrorRetainsFailureIdentityAndCopiesError(t *testing.T) {
	store := newFinishedStore()
	now := time.Unix(1, 0)
	empty := ""
	store.park("q", "c", queryOutcome{failure: &empty}, now)
	if store.total != 64 {
		t.Fatal("empty error became successful empty result", store.total)
	}
	got := store.get("q", "c", now)
	if got.outcome.failure == nil {
		t.Fatal("empty failure disappeared")
	}
	*got.outcome.failure = "mutated"
	if fresh := store.get("q", "c", now); fresh.outcome.failure == nil || *fresh.outcome.failure != "" {
		t.Fatal("status changed retained error")
	}
}
