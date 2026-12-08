package usage

import (
	"context"
	"log/slog"
	"time"

	"otto/internal/core"
	"otto/internal/usage/reportmodel"
)

func (e *Engine) flushLegacyBudget(ctx context.Context) bool {
	e.mu.RLock()
	writer := e.writer
	e.mu.RUnlock()
	if writer == nil {
		return false
	}
	timeout, cancel := context.WithTimeout(ctx, 125*time.Second)
	defer cancel()
	return writer.flushAndWait(timeout, true)
}
func (e *Engine) parkedTotals(key totalsKey, gen *uint64) ([]SessionTotals, bool) {
	value, ok := e.reports.last[key]
	if !ok || value.day != e.now().UTC().Format("2006-01-02") || gen != nil && value.generation != *gen {
		return nil, false
	}
	return cloneTotals(value.rows), true
}

// SessionTotalsForBudget never authorizes from stale rows after accepted spend
// fails delivery. Its successful scans do not reset the foreground idle clock.
func (e *Engine) SessionTotalsForBudget(ctx context.Context, days uint32, ottoOnly bool) ([]SessionTotals, error) {
	if err := e.FlushIngestion(ctx); err != nil {
		return nil, err
	}
	e.ingestion.open.Lock()
	journal := e.ingestion.journal
	e.ingestion.open.Unlock()
	if journal != nil {
		pending, err := journal.PendingCount(ctx)
		if err != nil {
			return nil, journalError(err)
		}
		if pending > 0 {
			return nil, core.Error{Kind: core.Upstream, Detail: "usage journal has undelivered rows"}
		}
	}
	ch := e.ClickHouse()
	if ch == nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "usage engine unavailable"}
	}
	if e.PendingLegacy() > 0 && (!e.flushLegacyBudget(ctx) || e.PendingLegacy() > 0) {
		return nil, core.Error{Kind: core.Upstream, Detail: "usage writer failed to flush pending events"}
	}
	key := totalsKey{days, ottoOnly}
	e.reports.mu.Lock()
	defer e.reports.mu.Unlock()
	gen := e.UsageGeneration()
	if ch.Parked() {
		if rows, ok := e.parkedTotals(key, &gen); ok {
			return rows, nil
		}
	}
	if m := e.reports.memo; m != nil && m.key == key && m.generation == gen && time.Since(m.at) < 5*time.Second {
		return cloneTotals(m.rows), nil
	}
	if ch.Parked() {
		if rows, ok := e.parkedTotals(key, &gen); ok {
			return rows, nil
		}
	}
	raw, ran, err := ch.queryValuesBackground(ctx, reportmodel.SessionTotalsSQL(days, ottoOnly), true)
	if err != nil {
		if !ch.ServerAlive() {
			e.raiseHeal()
		}
		return nil, err
	}
	if !ran {
		return nil, core.Error{Kind: core.Upstream, Detail: "usage engine parked during budget scan"}
	}
	rows, err := decodeUsageRows[SessionTotals](raw)
	if err != nil {
		return nil, err
	}
	e.rememberTotals(key, gen, rows)
	return cloneTotals(rows), nil
}

// SessionTotalsBackground preserves the source optional background contract:
// unavailable/failed scans return ok=false, while a real empty result is true.
func (e *Engine) SessionTotalsBackground(ctx context.Context, days uint32, ottoOnly bool) ([]SessionTotals, bool) {
	if err := e.FlushIngestion(ctx); err != nil {
		slog.Warn("usage: budget delivery failed (pending rows retained)", "error", err)
		return nil, false
	}
	ch := e.ClickHouse()
	if ch == nil {
		return nil, false
	}
	if e.PendingLegacy() > 0 {
		e.flushLegacyBudget(ctx)
		if e.PendingLegacy() > 0 {
			return nil, false
		}
	}
	key := totalsKey{days, ottoOnly}
	if ch.Parked() {
		e.reports.mu.Lock()
		defer e.reports.mu.Unlock()
		return e.parkedTotals(key, nil)
	}
	e.FlushLegacy(ctx, false)
	if e.PendingLegacy() > 0 {
		return nil, false
	}
	e.reports.mu.Lock()
	defer e.reports.mu.Unlock()
	gen := e.UsageGeneration()
	if m := e.reports.memo; m != nil && m.key == key && m.generation == gen && time.Since(m.at) < 5*time.Second {
		return cloneTotals(m.rows), true
	}
	raw, ran, err := ch.queryValuesBackground(ctx, reportmodel.SessionTotalsSQL(days, ottoOnly), false)
	if err != nil {
		slog.Debug("usage: background totals scan failed", "error", err)
		return nil, false
	}
	if !ran {
		return e.parkedTotals(key, nil)
	}
	rows, err := decodeUsageRows[SessionTotals](raw)
	if err != nil {
		slog.Debug("usage: background totals decode failed", "error", err)
		return nil, false
	}
	e.rememberTotals(key, gen, rows)
	return cloneTotals(rows), true
}
