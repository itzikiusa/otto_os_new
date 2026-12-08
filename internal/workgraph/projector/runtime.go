package projector

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"otto/internal/events"
	"otto/internal/sessionsrepo"
	"otto/internal/workgraph"
	"otto/internal/workspaces"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const ReconcileDefaultSeconds = uint64(300)
const SafetyNetSeconds = uint64(1800)

type SessionOptions struct{ ReconcileSeconds *uint64 }
type SessionProjector struct {
	ctx          context.Context
	cancel       context.CancelFunc
	service      *workgraph.Service
	sessions     *sessionsrepo.Repo
	workspaces   *workspaces.Repo
	events       *events.Bus
	seconds      uint64
	period       time.Duration
	lagged       atomic.Bool
	mu           sync.Mutex
	closed       bool
	tasks, loops sync.WaitGroup
	initialDone  chan struct{}
}

func ParseReconcileSeconds(raw string) uint64 {
	value := strings.TrimSpace(raw)
	if strings.HasPrefix(value, "+") {
		value = value[1:]
	}
	n, e := strconv.ParseUint(value, 10, 64)
	if e != nil {
		return ReconcileDefaultSeconds
	}
	return n
}
func ReconcileDue(lagged bool, sinceFull time.Duration, tickSeconds uint64) bool {
	full := tickSeconds
	if full == ReconcileDefaultSeconds {
		full = SafetyNetSeconds
	}
	return lagged || sinceFull >= 0 && uint64(sinceFull/time.Second) >= full
}

// NewSessions starts only the actual sessions/trails slice, including its boot
// session reconcile. It is not a substitute for full multi-feature backfill.
func NewSessions(parent context.Context, service *workgraph.Service, sessions *sessionsrepo.Repo, spaces *workspaces.Repo, bus *events.Bus, options ...SessionOptions) (*SessionProjector, error) {
	opt := SessionOptions{}
	if len(options) > 0 {
		opt = options[0]
	}
	p, e := newSessions(parent, service, sessions, spaces, bus, opt)
	if e != nil {
		return nil, e
	}
	p.start()
	return p, nil
}
func newSessions(parent context.Context, service *workgraph.Service, sessions *sessionsrepo.Repo, spaces *workspaces.Repo, bus *events.Bus, opt SessionOptions) (*SessionProjector, error) {
	if parent == nil || service == nil || service.Repo() == nil || sessions == nil || spaces == nil || bus == nil {
		return nil, errors.New("session projector requires lifetime and actual workgraph/session/workspace/event services")
	}
	seconds := ParseReconcileSeconds(os.Getenv("OTTO_WORKGRAPH_RECONCILE_SECS"))
	if opt.ReconcileSeconds != nil {
		seconds = *opt.ReconcileSeconds
	}
	ctx, cancel := context.WithCancel(parent)
	return &SessionProjector{ctx: ctx, cancel: cancel, service: service, sessions: sessions, workspaces: spaces, events: bus, seconds: seconds, period: boundedPeriod(seconds), initialDone: make(chan struct{})}, nil
}
func (p *SessionProjector) admit(caller context.Context) (context.Context, func(), bool) {
	p.mu.Lock()
	if p.closed || p.ctx.Err() != nil {
		p.mu.Unlock()
		return nil, nil, false
	}
	p.tasks.Add(1)
	p.mu.Unlock()
	ctx, cancel := context.WithCancel(caller)
	stop := context.AfterFunc(p.ctx, cancel)
	return ctx, func() { stop(); cancel(); p.tasks.Done() }, true
}
func (p *SessionProjector) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.cancel()
	p.loops.Wait()
	p.tasks.Wait()
}

// InitialBackfillDone observes the existing startup worker's completion. It
// neither delays construction nor changes events, reconciliation or Close.
// Completion includes cancellation: it is an ownership barrier, not a claim
// that the backfill succeeded. Integration fixtures use it before seeding rows.
func (p *SessionProjector) InitialBackfillDone() <-chan struct{} { return p.initialDone }

func (p *SessionProjector) start() { p.startWith(p.reconcileAllSessions, p.handleEvent) }
func (p *SessionProjector) startWith(backfill func(context.Context), handle func(context.Context, events.Event)) {
	rx := p.events.Subscribe()
	p.loops.Add(2)
	go func() { defer p.loops.Done(); defer close(p.initialDone); backfill(p.ctx) }()
	go func() {
		defer p.loops.Done()
		defer rx.Close()
		for {
			event, e := rx.Recv(p.ctx)
			if e != nil {
				var lag *events.LaggedError
				if errors.As(e, &lag) {
					p.lagged.Store(true)
					slog.Warn("workgraph session projector lagged", "skipped", lag.Skipped)
					continue
				}
				return
			}
			started := time.Now()
			handle(p.ctx, event)
			if elapsed := time.Since(started); elapsed >= 25*time.Millisecond {
				slog.Debug("workgraph session projector: slow event", "elapsed_ms", elapsed.Milliseconds())
			}
		}
	}()
	if p.seconds > 0 {
		p.loops.Add(1)
		go p.reconcileLoopWith(backfill)
	}
}

// Source intervals store u64 seconds; chunk waits avoid wrapping them through
// Go's narrower nanosecond Duration. Normal intervals keep fixed ticker timing.
func boundedPeriod(seconds uint64) time.Duration {
	if seconds > uint64((1<<63-1)/int64(time.Second)) {
		return 0
	}
	return time.Duration(seconds) * time.Second
}
func (p *SessionProjector) reconcileLoop() { p.reconcileLoopWith(p.reconcileAllSessions) }
func (p *SessionProjector) reconcileLoopWith(backfill func(context.Context)) {
	defer p.loops.Done()
	lastFull := time.Now()
	reconcile := func() {
		missed := p.lagged.Swap(false)
		if ReconcileDue(missed, time.Since(lastFull), p.seconds) {
			backfill(p.ctx)
			lastFull = time.Now()
		}
	}
	if p.period > 0 {
		tick := time.NewTicker(p.period)
		defer tick.Stop()
		for {
			select {
			case <-p.ctx.Done():
				return
			case <-tick.C:
				reconcile()
			}
		}
	}
	const chunkSeconds = uint64((1<<63 - 1) / int64(time.Second))
	for {
		remaining := p.seconds
		for remaining > 0 {
			chunk := min(remaining, chunkSeconds)
			timer := time.NewTimer(time.Duration(chunk) * time.Second)
			select {
			case <-p.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				remaining -= chunk
			}
		}
		reconcile()
	}
}
