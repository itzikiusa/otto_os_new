package usage

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// WriterOptions is a fixture/host timing seam; zero values select source bounds.
// Production hosts should use zero options.
type WriterOptions struct {
	Interval, MaxDefer, Drain time.Duration
	Batch, Retain             int
	encode                    func([]Event) string
	processed                 func()
}

func defaultWriterOptions(o WriterOptions) WriterOptions {
	if o.Interval <= 0 {
		o.Interval = 90 * time.Second
	}
	if o.MaxDefer <= 0 {
		o.MaxDefer = 30 * time.Minute
	}
	if o.Drain <= 0 {
		o.Drain = 15 * time.Second
	}
	if o.Batch <= 0 {
		o.Batch = 2000
	}
	if o.Retain <= 0 {
		o.Retain = 20000
	}
	if o.encode == nil {
		o.encode = eventsNDJSON
	}
	return o
}

type writerBuffer struct {
	buf   []Event
	since *time.Time
}

func (w *writerBuffer) push(event Event, now time.Time) {
	if w.since == nil {
		w.since = &now
	}
	w.buf = append(w.buf, event)
}
func parkedAction(w *writerBuffer, final bool, maxDefer time.Duration, retain int, now time.Time) bool {
	return final || len(w.buf) >= retain || w.since != nil && now.Sub(*w.since) >= maxDefer
}
func eventsNDJSON(events []Event) string {
	var out strings.Builder
	for _, event := range events {
		if b, e := json.Marshal(event); e == nil {
			out.Write(b)
			out.WriteByte('\n')
		}
	}
	return out.String()
}

type legacyWriter struct {
	ch                         *ClickHouse
	counters                   *usageCounters
	heal                       func()
	options                    WriterOptions
	now                        func() time.Time
	ctx                        context.Context
	cancel                     context.CancelFunc
	done                       chan struct{}
	notify                     chan struct{}
	mu                         sync.Mutex
	queue                      []Event
	closed                     bool
	requested, wakeUpto, acked uint64
	ackChanged                 chan struct{}
}

func newLegacyWriter(ch *ClickHouse, counters *usageCounters, heal func(), options WriterOptions, now func() time.Time) *legacyWriter {
	ctx, cancel := context.WithCancel(context.Background())
	w := &legacyWriter{ch: ch, counters: counters, heal: heal, options: defaultWriterOptions(options), now: now, ctx: ctx, cancel: cancel, done: make(chan struct{}), notify: make(chan struct{}, 1), ackChanged: make(chan struct{})}
	go w.run()
	return w
}
func (w *legacyWriter) signal() {
	select {
	case w.notify <- struct{}{}:
	default:
	}
}
func (w *legacyWriter) enqueue(event Event) bool {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return false
	}
	w.queue = append(w.queue, event)
	w.counters.pendingLegacy.Add(1)
	w.mu.Unlock()
	w.signal()
	return true
}
func (w *legacyWriter) poke(wake bool) uint64 {
	w.mu.Lock()
	w.requested++
	n := w.requested
	if wake {
		w.wakeUpto = n
	}
	w.mu.Unlock()
	w.signal()
	return n
}
func (w *legacyWriter) flushAndWait(ctx context.Context, wake bool) bool {
	n := w.poke(wake)
	for {
		w.mu.Lock()
		if w.acked >= n {
			w.mu.Unlock()
			return true
		}
		changed := w.ackChanged
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-w.done:
			return false
		case <-changed:
		}
	}
}
func (w *legacyWriter) ack(n uint64) {
	w.mu.Lock()
	if n > w.acked {
		w.acked = n
	}
	close(w.ackChanged)
	w.ackChanged = make(chan struct{})
	w.mu.Unlock()
}
func (w *legacyWriter) stop(ctx context.Context) {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	w.signal()
	timer := time.NewTimer(w.options.Drain)
	defer timer.Stop()
	select {
	case <-w.done:
		return
	case <-ctx.Done():
	case <-timer.C:
	}
	w.cancel()
	<-w.done
}
func saturatingSubtract(counter interface {
	Load() uint64
	CompareAndSwap(uint64, uint64) bool
}, n uint64) {
	for {
		old := counter.Load()
		next := uint64(0)
		if old > n {
			next = old - n
		}
		if counter.CompareAndSwap(old, next) {
			return
		}
	}
}
func (w *legacyWriter) flush(buffer *writerBuffer, wake bool) bool {
	before := len(buffer.buf)
	defer func() {
		removed := before - len(buffer.buf)
		if removed > 0 {
			saturatingSubtract(&w.counters.pendingLegacy, uint64(removed))
		}
	}()
	if len(buffer.buf) == 0 {
		return true
	}
	if w.ch.Parked() && !parkedAction(buffer, wake, w.options.MaxDefer, w.options.Retain, w.now()) {
		return false
	}
	// Defer checks precede serialization. One failed/held flush only retries at
	// the next size threshold, timer, read barrier, or explicit wake notification.
	payload := w.options.encode(buffer.buf)
	sent, err := w.ch.InsertNDJSONBackground(w.ctx, "usage_events", payload)
	if err == nil && !sent {
		if !parkedAction(buffer, wake, w.options.MaxDefer, w.options.Retain, w.now()) {
			return false
		}
		lease, e := w.ch.WakeBackground(w.ctx)
		err = e
		if err == nil {
			sent, err = w.ch.InsertNDJSONBackground(w.ctx, "usage_events", payload)
			lease.Close()
			if err == nil && !sent {
				err = internal("usage: clickhouse parked again mid-flush", nil)
			}
		}
	}
	if err != nil {
		slog.Warn("usage: flush failed", "error", err)
		if len(buffer.buf) > w.options.Retain {
			drop := len(buffer.buf) - w.options.Retain
			copy(buffer.buf, buffer.buf[drop:])
			buffer.buf = buffer.buf[:w.options.Retain]
			slog.Warn("usage: retained buffer full — dropped oldest events", "count", drop)
		}
		if !w.ch.ServerAlive() {
			w.heal()
		}
		return false
	}
	buffer.buf = nil
	buffer.since = nil
	w.counters.generation.Add(1)
	return true
}
func (w *legacyWriter) run() {
	defer close(w.done)
	defer w.cancel()
	buffer := writerBuffer{}
	var deadline time.Time
	trigger := w.options.Batch
	for {
		w.mu.Lock()
		queue := w.queue
		w.queue = nil
		closed := w.closed
		target := w.requested
		request := target > w.acked
		wake := w.wakeUpto > w.acked
		w.mu.Unlock()
		for _, event := range queue {
			buffer.push(event, w.now())
			if len(buffer.buf) < trigger {
				if deadline.IsZero() {
					deadline = w.now().Add(w.options.Interval)
				}
			} else {
				written := w.flush(&buffer, false)
				if written {
					trigger = w.options.Batch
				} else {
					trigger = len(buffer.buf) + w.options.Batch
				}
				if len(buffer.buf) == 0 {
					deadline = time.Time{}
				} else if deadline.IsZero() || !deadline.After(w.now()) {
					deadline = w.now().Add(w.options.Interval)
				}
			}
			if w.options.processed != nil {
				w.options.processed()
			}
		}
		if closed {
			w.flush(&buffer, true)
			return
		}
		if request {
			written := w.flush(&buffer, wake)
			w.ack(target)
			if written {
				trigger = w.options.Batch
			} else {
				trigger = len(buffer.buf) + w.options.Batch
			}
			if len(buffer.buf) == 0 {
				deadline = time.Time{}
			} else if deadline.IsZero() || !deadline.After(w.now()) {
				deadline = w.now().Add(w.options.Interval)
			}
		}
		var tick <-chan time.Time
		var timer *time.Timer
		if !deadline.IsZero() {
			after := deadline.Sub(w.now())
			if after < 0 {
				after = 0
			}
			timer = time.NewTimer(after)
			tick = timer.C
		}
		select {
		case <-w.ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-w.notify:
			if timer != nil {
				timer.Stop()
			}
		case <-tick:
			written := w.flush(&buffer, false)
			if written {
				trigger = w.options.Batch
			} else {
				trigger = len(buffer.buf) + w.options.Batch
			}
			if len(buffer.buf) == 0 {
				deadline = time.Time{}
			} else {
				deadline = w.now().Add(w.options.Interval)
			}
		}
	}
}
func (e *Engine) Record(event Event) {
	stampTS(&event, e.now())
	e.counters.lastRecord.Store(unixNow(e.now()))
	e.mu.RLock()
	w := e.writer
	e.mu.RUnlock()
	if w != nil && w.enqueue(event) {
		e.counters.generation.Add(1)
	}
}
func (e *Engine) UsageGeneration() uint64 { return e.counters.generation.Load() }
func (e *Engine) PendingLegacy() uint64   { return e.counters.pendingLegacy.Load() }
func (e *Engine) FlushLegacy(ctx context.Context, wake bool) bool {
	e.mu.RLock()
	w := e.writer
	e.mu.RUnlock()
	if w == nil {
		return false
	}
	within, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return w.flushAndWait(within, wake)
}
func (e *Engine) InsertEvents(ctx context.Context, events []Event) error {
	ch := e.ClickHouse()
	if ch == nil {
		return nil
	}
	if err := ch.InsertNDJSON(ctx, "usage_events", eventsNDJSON(events)); err != nil {
		return err
	}
	if len(events) > 0 {
		e.counters.generation.Add(1)
	}
	return nil
}
