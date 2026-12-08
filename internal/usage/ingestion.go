package usage

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"otto/internal/core"
	"otto/internal/transcript"
	"otto/internal/usage/journal"
	"otto/internal/usage/model"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Event = model.Event
type DurableEvent = model.DurableEvent

type ingestionState struct {
	open     sync.Mutex
	delivery sync.Mutex
	journal  *journal.Journal
}
type usageCounters struct {
	generation      atomic.Uint64
	lastRecord      atomic.Uint64
	pendingLegacy   atomic.Uint64
	lastMetricsRead atomic.Uint64
}

func (e *Engine) getJournal(ctx context.Context) (*journal.Journal, error) {
	e.ingestion.open.Lock()
	defer e.ingestion.open.Unlock()
	if e.ingestion.journal != nil {
		return e.ingestion.journal, nil
	}
	if err := os.MkdirAll(e.dir, 0755); err != nil {
		return nil, internal("usage journal directory: ", err)
	}
	j, err := journal.Open(ctx, transcript.JoinPath(e.dir, "usage-ingestion.sqlite3"))
	if err != nil {
		return nil, journalError(err)
	}
	e.ingestion.journal = j
	return j, nil
}
func journalError(err error) error { return internal("usage ingestion journal: ", err) }
func (e *Engine) IngestionCheckpoint(ctx context.Context) (json.RawMessage, error) {
	j, err := e.getJournal(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := j.Checkpoint(ctx)
	if err != nil {
		return nil, journalError(err)
	}
	return raw, nil
}
func stampTS(event *Event, now time.Time) {
	if event.TS == nil || *event.TS == "" {
		s := now.UTC().Format("2006-01-02T15:04:05.000Z")
		event.TS = &s
	} else {
		s := *event.TS
		event.TS = &s
	}
}
func (e *Engine) CommitIngestion(ctx context.Context, checkpoint json.RawMessage, events []Event) error {
	var accepted []Event
	if e.Config().Enabled {
		accepted = append([]Event(nil), events...)
		for i := range accepted {
			stampTS(&accepted[i], e.now())
		}
	}
	j, err := e.getJournal(ctx)
	if err != nil {
		return err
	}
	if err = j.Commit(ctx, checkpoint, accepted); err != nil {
		return journalError(err)
	}
	if len(events) > 0 {
		e.counters.lastRecord.Store(unixNow(e.now()))
		e.counters.generation.Add(1)
	}
	return nil
}
func (e *Engine) PendingIngestion(ctx context.Context) (uint64, error) {
	j, err := e.getJournal(ctx)
	if err != nil {
		return 0, err
	}
	n, err := j.PendingCount(ctx)
	if err != nil {
		return 0, journalError(err)
	}
	return n, nil
}
func (e *Engine) FlushIngestion(ctx context.Context) error {
	if !e.Config().Enabled {
		return nil
	}
	e.ingestion.delivery.Lock()
	defer e.ingestion.delivery.Unlock()
	j, err := e.getJournal(ctx)
	if err != nil {
		return err
	}
	remaining, err := j.PendingCount(ctx)
	if err != nil {
		return journalError(err)
	}
	if remaining == 0 {
		return nil
	}
	ch := e.ClickHouse()
	if ch == nil {
		return core.Error{Kind: core.Upstream, Detail: "usage engine unavailable; journal retained"}
	}
	lease, err := ch.WakeBackground(ctx)
	if err != nil {
		return err
	}
	defer lease.Close()
	for remaining > 0 {
		limit := remaining
		if limit > 2000 {
			limit = 2000
		}
		rows, err := j.Pending(ctx, uint32(limit))
		if err != nil {
			return journalError(err)
		}
		if len(rows) == 0 {
			break
		}
		lines := make([]string, len(rows))
		for i, row := range rows {
			b, e := json.Marshal(row)
			if e != nil {
				return internal("usage outbox encode: ", e)
			}
			lines[i] = string(b)
		}
		sent, err := ch.InsertNDJSONBackground(ctx, "usage_events_durable", strings.Join(lines, "\n"))
		if err != nil {
			return err
		}
		if !sent {
			return core.Error{Kind: core.Upstream, Detail: "usage parked during delivery"}
		}
		if err = j.Ack(ctx, rows); err != nil {
			return journalError(err)
		}
		if uint64(len(rows)) > remaining {
			remaining = 0
		} else {
			remaining -= uint64(len(rows))
		}
		e.counters.generation.Add(1)
	}
	return nil
}
func (e *Engine) closeIngestion() {
	e.ingestion.open.Lock()
	defer e.ingestion.open.Unlock()
	if e.ingestion.journal != nil {
		_ = e.ingestion.journal.Close()
		e.ingestion.journal = nil
	}
}
func (e *Engine) ingestionLoop() {
	defer e.wg.Done()
	timer := time.NewTicker(90 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-timer.C:
			if err := e.FlushIngestion(e.ctx); err != nil {
				slog.Warn("usage: durable delivery deferred", "error", err)
			}
		}
	}
}
func (e *Engine) now() time.Time {
	if e.options.Now != nil {
		return e.options.Now()
	}
	return time.Now()
}
func unixNow(now time.Time) uint64 {
	seconds := now.Unix()
	if seconds < 0 {
		return 0
	}
	return uint64(seconds)
}
