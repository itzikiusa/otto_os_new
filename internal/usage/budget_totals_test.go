package usage

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBudgetTotalsParkedCacheGenerationDayAndNoIdleTouch(t *testing.T) {
	var calls atomic.Int32
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); io.WriteString(w, reportSessionRow+"\n") }))
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	e := &Engine{ch: ch, options: EngineOptions{Now: func() time.Time { return now }}}
	if _, err := e.SessionTotals(context.Background(), 30, false); err != nil {
		t.Fatal(err)
	}
	ch.mu.Lock()
	last := ch.lastUse
	ch.mu.Unlock()
	rows, err := e.SessionTotalsForBudget(context.Background(), 30, false)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	ch.mu.Lock()
	if ch.lastUse != last {
		t.Error("background read touched idle clock")
	}
	ch.mu.Unlock()
	parked, err := ch.MaybePark(context.Background(), 0)
	if !parked || err != nil {
		t.Fatal(parked, err)
	}
	if rows, err = e.SessionTotalsForBudget(context.Background(), 30, false); err != nil || len(rows) != 1 || !ch.Parked() || calls.Load() != 1 {
		t.Fatal(rows, err, calls.Load(), ch.Parked())
	}
	e.counters.generation.Add(1)
	if rows, err = e.SessionTotalsForBudget(context.Background(), 30, false); err != nil || len(rows) != 1 || ch.Parked() || calls.Load() != 2 {
		t.Fatal(rows, err, calls.Load(), ch.Parked())
	}
	ch.MaybePark(context.Background(), 0)
	now = now.Add(24 * time.Hour)
	if rows, ok := e.SessionTotalsBackground(context.Background(), 30, false); ok || rows != nil || !ch.Parked() {
		t.Fatal("stale yesterday budget cache", rows, ok)
	}
	// Source keeps its five-second memo separately from the day-bounded parked
	// fallback. Expire the memo before asserting that yesterday cannot be reused.
	e.reports.mu.Lock()
	e.reports.memo.at = time.Now().Add(-6 * time.Second)
	e.reports.mu.Unlock()
	if _, err = e.SessionTotalsForBudget(context.Background(), 30, false); err != nil || calls.Load() != 3 || ch.Parked() {
		t.Fatal(err, calls.Load(), ch.Parked())
	}
}
func TestBudgetTotalsNeverReadsPastUndeliveredSpend(t *testing.T) {
	e := &Engine{}
	if _, err := e.SessionTotalsForBudget(context.Background(), 30, false); err == nil || !strings.Contains(err.Error(), "usage engine unavailable") {
		t.Fatal(err)
	}
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("pending legacy spend admitted a query") }))
	e = &Engine{ch: ch}
	e.counters.pendingLegacy.Store(1)
	if _, err := e.SessionTotalsForBudget(context.Background(), 30, false); err == nil || !strings.Contains(err.Error(), "writer failed to flush pending events") {
		t.Fatal(err)
	}
	if _, ok := e.SessionTotalsBackground(context.Background(), 30, false); ok {
		t.Fatal("background returned stale spend")
	}
}
