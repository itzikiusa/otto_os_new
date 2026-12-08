package channels

import (
	"context"
	"errors"
	"os"
	"otto/internal/channelmodel"
	"otto/internal/chronotime"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const TurnHoldCap = 10 * time.Minute

// InteractionImprover is the actual host improvement engine boundary. Nil is
// the source disabled mode, never a fabricated improvement notification.
type InteractionImprover interface {
	EvolveInteraction(context.Context, string) *string
}
type MirrorOptions struct {
	Manager       *sessionmanager.Manager
	Lifecycle     context.Context
	Home, DataDir *string
	TempRoots     []string
	Improver      InteractionImprover
}
type mirrorDestination struct {
	adapter    Adapter
	chat       string
	thread     *string
	agentReply bool
}
type mirrorEntry struct {
	ctx                            context.Context
	cancel                         context.CancelFunc
	done                           chan struct{}
	mu                             sync.Mutex
	dest                           mirrorDestination
	live                           bool
	notify                         chan struct{}
	newTurn                        atomic.Bool
	loopWake, tailWake, typingWake chan struct{}
}

func (e *mirrorEntry) signal() {
	for _, ch := range []chan struct{}{e.loopWake, e.tailWake, e.typingWake} {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
func (e *mirrorEntry) setLive(live bool) {
	e.mu.Lock()
	e.live = live
	close(e.notify)
	e.notify = make(chan struct{})
	e.mu.Unlock()
	e.signal()
}
func (e *mirrorEntry) isLive() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.live }
func (e *mirrorEntry) destination() mirrorDestination {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.dest
}

// Mirror owns every tailer, typing task and improvement it admits. Manager,
// adapters and persistence are borrowed and are never closed by Mirror.Close.
type Mirror struct {
	o       MirrorOptions
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	entries map[string]*mirrorEntry
	closed  bool
	wg      sync.WaitGroup
	done    chan struct{}
	once    sync.Once
}

func NewMirror(o MirrorOptions) (*Mirror, error) {
	if o.Manager == nil || o.Lifecycle == nil {
		return nil, errors.New("channel mirror requires actual manager and lifecycle")
	}
	if o.Home != nil {
		v := *o.Home
		o.Home = &v
	}
	if o.DataDir != nil {
		v := *o.DataDir
		o.DataDir = &v
	}
	if o.TempRoots == nil {
		o.TempRoots = []string{"/tmp", os.TempDir()}
	} else {
		o.TempRoots = append([]string{}, o.TempRoots...)
	}
	ctx, cancel := context.WithCancel(o.Lifecycle)
	return &Mirror{o: o, ctx: ctx, cancel: cancel, entries: map[string]*mirrorEntry{}, done: make(chan struct{})}, nil
}
func mirrorNil(a Adapter) bool {
	if a == nil {
		return true
	}
	v := reflect.ValueOf(a)
	return (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil()
}
func (m *Mirror) Attach(ctx context.Context, id string, a Adapter, chat string, thread *string, agentReply bool) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if mirrorNil(a) {
		return errors.New("channel mirror requires actual adapter")
	}
	if thread != nil {
		v := *thread
		thread = &v
	}
	dest := mirrorDestination{a, chat, thread, agentReply}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.ctx.Err() != nil {
		return errors.New("channel mirror is closed")
	}
	if e := m.entries[id]; e != nil && e.ctx.Err() == nil {
		e.mu.Lock()
		e.dest = dest
		e.mu.Unlock()
		return nil
	}
	run, cancel := context.WithCancel(m.ctx)
	e := &mirrorEntry{ctx: run, cancel: cancel, done: make(chan struct{}), dest: dest, live: true, notify: make(chan struct{}), loopWake: make(chan struct{}, 1), tailWake: make(chan struct{}, 1), typingWake: make(chan struct{}, 1)}
	m.entries[id] = e
	since := chronotime.Now()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer close(e.done)
		defer e.setLive(false)
		defer cancel()
		defer func() {
			m.mu.Lock()
			if m.entries[id] == e {
				delete(m.entries, id)
			}
			m.mu.Unlock()
		}()
		m.run(id, e, since)
	}()
	return nil
}
func (m *Mirror) BeginTurn(id string) {
	m.mu.Lock()
	e := m.entries[id]
	m.mu.Unlock()
	if e != nil {
		e.newTurn.Store(true)
		e.setLive(true)
	}
}
func (m *Mirror) WaitTurnDone(ctx context.Context, id string, cap time.Duration) error {
	m.mu.Lock()
	e := m.entries[id]
	m.mu.Unlock()
	if e == nil {
		return nil
	}
	timer := time.NewTimer(cap)
	defer timer.Stop()
	for {
		e.mu.Lock()
		live, notify := e.live, e.notify
		e.mu.Unlock()
		if !live {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-e.ctx.Done():
			return nil
		case <-timer.C:
			return nil
		case <-notify:
		}
	}
}
func (m *Mirror) Cancel(id string) {
	m.mu.Lock()
	e := m.entries[id]
	m.mu.Unlock()
	if e != nil {
		e.cancel()
	}
}
func (m *Mirror) Close(ctx context.Context) error {
	m.once.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.cancel()
		m.mu.Unlock()
		go func() { m.wg.Wait(); close(m.done) }()
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.done:
		return nil
	}
}
func (m *Mirror) spawn(fn func(context.Context)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.ctx.Err() != nil {
		return
	}
	m.wg.Add(1)
	go func() { defer m.wg.Done(); fn(m.ctx) }()
}
func (m *Mirror) waitArtifact(id string, e *mirrorEntry) (string, string, string, bool) {
	deadline := time.Now().Add(120 * time.Second)
	for {
		if e.ctx.Err() != nil {
			return "", "", "", false
		}
		if row, err := m.o.Manager.Get(e.ctx, id); err == nil {
			if row.Provider != "claude" && row.Provider != "codex" {
				return "", "", "", false
			}
			if path := m.o.Manager.ActivityArtifact(e.ctx, id); path != nil {
				return row.CWD, *path, row.Provider, true
			}
		}
		if !time.Now().Before(deadline) {
			return "", "", "", false
		}
		if !mirrorSleep(e.ctx, 500*time.Millisecond) {
			return "", "", "", false
		}
	}
}
func mirrorFeed(ctx context.Context, d mirrorDestination, mid **string, body string) feedSend {
	if *mid == nil {
		id, e := d.adapter.Send(ctx, d.chat, d.thread, body)
		if e != nil {
			return classifySendError(e)
		}
		*mid = &id
		return feedOK
	}
	return classifySendError(d.adapter.Edit(ctx, d.chat, **mid, body))
}

type mirrorPending struct {
	dest     mirrorDestination
	delivery mirrorDelivery
	retryAt  time.Time
}
type mirrorEventQueue struct {
	mu     sync.Mutex
	events []RelayEvent
	wake   chan struct{}
}

func (q *mirrorEventQueue) push(e RelayEvent) {
	q.mu.Lock()
	q.events = append(q.events, e)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}
func (q *mirrorEventQueue) pop() (RelayEvent, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.events) == 0 {
		return RelayEvent{}, false
	}
	e := q.events[0]
	q.events[0] = RelayEvent{}
	q.events = q.events[1:]
	if len(q.events) > 0 {
		select {
		case q.wake <- struct{}{}:
		default:
		}
	}
	return e, true
}
func (m *Mirror) typing(e *mirrorEntry, every time.Duration) {
	for e.ctx.Err() == nil {
		if !e.isLive() {
			select {
			case <-e.ctx.Done():
				return
			case <-e.typingWake:
			}
			continue
		}
		d := e.destination()
		if !d.adapter.SupportsTyping() {
			select {
			case <-e.ctx.Done():
				return
			case <-e.typingWake:
			}
			continue
		}
		_ = d.adapter.Typing(e.ctx, d.chat)
		if !mirrorSleep(e.ctx, every) {
			return
		}
	}
}
func (m *Mirror) run(id string, e *mirrorEntry, since chronotime.Time) {
	cwd, path, provider, ok := m.waitArtifact(id, e)
	if !ok {
		if e.ctx.Err() == nil {
			d := e.destination()
			_, _ = d.adapter.SendNotice(e.ctx, d.chat, d.thread, "Otto could not read this agent's reply transcript. Open its session in Otto to see the result.")
		}
		return
	}
	q := &mirrorEventQueue{wake: make(chan struct{}, 1)}
	var tasks sync.WaitGroup
	tasks.Add(2)
	tailCtx, tailCancel := context.WithCancel(e.ctx)
	defer func() { tailCancel(); e.cancel(); tasks.Wait() }()
	home := ""
	if m.o.Home != nil {
		home = *m.o.Home
	}
	go func() {
		defer tasks.Done()
		relayTail(tailCtx, path, &since, provider, home, &relayActivity{value: e.isLive, changed: e.tailWake}, q.push, relayCadence{300 * time.Millisecond, 3 * time.Second}, nil)
	}()
	go func() { defer tasks.Done(); m.typing(e, 4*time.Second) }()
	d := e.destination()
	lines := []string{}
	var mid *string
	lastEdit := time.Now().Add(-5 * time.Second)
	var lastFinal *string
	pending := []mirrorPending{}
	var idx uint64
	feed := mirrorFeedHealth{}
	ticks := 0
	watchdog := mirrorWatchdog{timeout: TurnHoldCap, last: time.Now()}
	status := newMirrorStatusClock(true, 3500*time.Millisecond, 30*time.Second)
	defer status.close()
	retry := time.NewTimer(time.Hour)
	defer retry.Stop()
	reset := func(t *time.Timer, delay time.Duration) {
		if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
		t.Reset(delay)
	}
	for e.ctx.Err() == nil {
		if e.newTurn.Swap(false) {
			mid = nil
			lines = nil
			lastFinal = nil
			idx = 0
			lastEdit = time.Now().Add(-5 * time.Second)
			feed = mirrorFeedHealth{}
			e.setLive(true)
			watchdog.begin(time.Now())
			d = e.destination()
			status.restart()
		}
		live := e.isLive()
		statusCh := status.channel(live)
		var retryCh <-chan time.Time
		if len(pending) > 0 {
			delay := time.Until(pending[0].retryAt)
			if delay < 0 {
				delay = 0
			}
			reset(retry, delay)
			retryCh = retry.C
		}
		select {
		case <-e.ctx.Done():
			return
		case <-e.loopWake:
			continue
		case <-retryCh:
			p := pending[0]
			pending = pending[1:]
			err := p.delivery.attempt(e.ctx, p.dest.adapter, p.dest.chat, p.dest.thread)
			if err != nil {
				if classifySendError(err) == feedRateLimited {
					p.retryAt = time.Now().Add(max(time.Second, mirrorReplyDelay(err)))
					pending = append([]mirrorPending{p}, pending...)
				} else {
					_, _ = p.dest.adapter.SendNotice(e.ctx, p.dest.chat, p.dest.thread, "Otto could not confirm delivery of the full reply. Open the session in Otto for the answer; sending it again may duplicate an accepted message.")
				}
			}
		case <-q.wake:
			evt, ok := q.pop()
			if !ok {
				continue
			}
			isFinal := evt.Kind == "final"
			if watchdog.activity(time.Now(), isFinal) {
				e.setLive(true)
			}
			if !isFinal {
				line := mirrorRenderTool(evt.Display, evt.Code, d.adapter.Channel() == channelmodel.Slack)
				lines = append(lines, line)
				if len(lines) > 250 {
					lines = lines[1:]
				}
				if feed.canSend(time.Now()) && time.Since(lastEdit) >= 2500*time.Millisecond {
					lastEdit = time.Now()
					feed.apply(mirrorFeed(e.ctx, d, &mid, mirrorRenderFeed(mirrorStatusHeader(idx), lines)), time.Now())
				}
				continue
			}
			e.setLive(false)
			suffix := "s"
			if len(lines) == 1 {
				suffix = ""
			}
			header := "🧠 done — " + strconv.Itoa(len(lines)) + " step" + suffix
			lastEdit = time.Now()
			if feed.canSend(lastEdit) {
				feed.apply(mirrorFeed(e.ctx, d, &mid, mirrorRenderFeed(header, lines)), time.Now())
			}
			messages := []string{}
			if d.agentReply {
				messages = mirrorMarked(evt.Text, "send")
			}
			if len(messages) == 0 {
				messages = []string{evt.Text}
			}
			joined := strings.Join(messages, "\x1e")
			if lastFinal != nil && *lastFinal == joined {
				continue
			}
			for _, body := range messages {
				clean := strings.TrimSpace(redactSecrets(mirrorStripFiles(body), true))
				if clean != "" {
					if len(pending) < 64 {
						pending = append(pending, mirrorPending{dest: d, delivery: mirrorDelivery{text: clean}, retryAt: time.Now()})
					} else {
						_, _ = d.adapter.SendNotice(e.ctx, d.chat, d.thread, "Otto's reply delivery queue is full. Open the session in Otto for this answer.")
					}
				}
			}
			for _, path := range mirrorMarked(evt.Text, "file") {
				m.uploadFile(e.ctx, d, path, cwd)
			}
			lastFinal = &joined
			if m.o.Improver != nil {
				original := d
				m.spawn(func(ctx context.Context) {
					if summary := m.o.Improver.EvolveInteraction(ctx, id); summary != nil {
						_ = mirrorPostReply(ctx, original.adapter, original.chat, original.thread, *summary)
					}
				})
			}
		case <-statusCh:
			idle := status.consume(live)
			if !idle && watchdog.check(time.Now()) {
				e.setLive(false)
				status.channel(false)
				continue
			}
			ticks++
			if idle || ticks >= 8 {
				ticks = 0
				row, err := m.o.Manager.Get(e.ctx, id)
				if err != nil || row.Archived || row.Status == sessionmodel.Exited {
					if len(pending) > 0 {
						e.setLive(false)
						status.channel(false)
						continue
					}
					return
				}
			}
			if !idle {
				if feed.canSend(time.Now()) && time.Since(lastEdit) >= 2500*time.Millisecond {
					lastEdit = time.Now()
					feed.apply(mirrorFeed(e.ctx, d, &mid, mirrorRenderFeed(mirrorStatusHeader(idx), lines)), time.Now())
				}
				idx++
				status.channel(true)
			} else {
				status.channel(false)
			}
		}
	}
}
