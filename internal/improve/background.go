package improve

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"time"

	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/sessionmodel"
)

// BackgroundClock only controls source supervisor/debounce timers. Provider
// budgets remain the engine's actual source deadlines.
type BackgroundClock interface {
	Now() chronotime.Time
	NewTimer(time.Duration) BackgroundTimer
}
type BackgroundTimer interface {
	C() <-chan time.Time
	Stop() bool
}
type BackgroundOptions struct{ Clock BackgroundClock }
type realBackgroundClock struct{}
type realBackgroundTimer struct{ *time.Timer }

func (realBackgroundClock) Now() chronotime.Time { return chronotime.Now() }
func (realBackgroundClock) NewTimer(d time.Duration) BackgroundTimer {
	return realBackgroundTimer{time.NewTimer(d)}
}
func (t realBackgroundTimer) C() <-chan time.Time { return t.Timer.C }

// Shutdown stops future scans/arms. Accepted analysis retains engine lifetime;
// Engine.Close must join it before borrowed Store/producer/event dependencies.
// Wait joins supervision and pending arms, not already-accepted analysis.
type BackgroundHandle struct {
	ctx            context.Context
	cancel         context.CancelFunc
	done           chan struct{}
	supervisorDone chan struct{}
	workers        sync.WaitGroup
}

func (h *BackgroundHandle) Shutdown() {
	if h != nil {
		h.cancel()
	}
}
func (h *BackgroundHandle) Wait(ctx context.Context) error {
	if h == nil {
		return nil
	}
	select {
	case <-h.done:
		return nil
	default:
	}
	select {
	case <-h.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (e *Engine) newBackground(o BackgroundOptions) (*BackgroundHandle, BackgroundClock, func(), error) {
	if o.Clock == nil {
		o.Clock = realBackgroundClock{}
	} else {
		value := reflect.ValueOf(o.Clock)
		switch value.Kind() {
		case reflect.Pointer, reflect.Map, reflect.Func, reflect.Slice, reflect.Chan, reflect.Interface:
			if value.IsNil() {
				return nil, nil, nil, invalid("improvement background clock must not be typed nil")
			}
		}
	}
	_, done, err := e.admit(e.ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	// The source receiver exiting does not retire already-armed debounce tasks.
	// Only explicit handle shutdown or the engine lifetime cancels their clock.
	ctx, cancel := context.WithCancel(e.ctx)
	h := &BackgroundHandle{ctx: ctx, cancel: cancel, done: make(chan struct{}), supervisorDone: make(chan struct{})}
	h.workers.Add(1)
	go func() { h.workers.Wait(); close(h.done) }()
	return h, o.Clock, func() { close(h.supervisorDone); h.workers.Done(); done() }, nil
}
func backgroundSleep(ctx context.Context, clock BackgroundClock, d time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	timer := clock.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C():
		return ctx.Err() == nil
	}
}
func (e *Engine) StartScheduler(o BackgroundOptions) (*BackgroundHandle, error) {
	h, clock, done, err := e.newBackground(o)
	if err != nil {
		return nil, err
	}
	go func() {
		defer done()
		var mu sync.Mutex
		flight := map[string]bool{}
		for h.ctx.Err() == nil {
			list, err := e.workspaces.ListUserAll(h.ctx)
			if err == nil {
				now := clock.Now()
				for _, ws := range list {
					if h.ctx.Err() != nil {
						return
					}
					if ws.Archived || !IsDue(cfgForWorkspace(ws), now) {
						continue
					}
					mu.Lock()
					busy := flight[ws.ID]
					mu.Unlock()
					if busy {
						continue
					}
					busy, _ = e.repo.hasRunning(h.ctx, ws.ID)
					if busy {
						continue
					}
					// Count before dispatch: Close cannot miss a scheduled worker. The DB
					// transaction remains the same actual cross-trigger admission authority.
					owned, release, err := e.admit(e.ctx)
					if err != nil {
						return
					}
					mu.Lock()
					flight[ws.ID] = true
					mu.Unlock()
					row, err := e.repo.createRunForTrigger(owned, ws.ID, TriggerScheduled)
					if err != nil {
						mu.Lock()
						delete(flight, ws.ID)
						mu.Unlock()
						release()
						continue
					}
					id := ws.ID
					go func() {
						defer release()
						defer func() { mu.Lock(); delete(flight, id); mu.Unlock() }()
						_ = e.executeWorkspaceAndSettle(owned, row.ID, id, nil, nil)
					}()
				}
			}
			// One timer starts after the complete scan, matching source sleep semantics.
			if !backgroundSleep(h.ctx, clock, 60*time.Second) {
				return
			}
		}
	}()
	return h, nil
}

type liveEpisode struct {
	generation uint64
	inFlight   bool
}

func (e *Engine) liveWatched(ctx context.Context, id string) bool {
	session, err := e.sessions.Get(ctx, id)
	if err != nil || session.Archived || session.Kind != sessionmodel.Agent || session.Provider == "shell" {
		return false
	}
	if value, err := orderedjson.Decode(session.Meta); err == nil {
		if object, ok := value.(*orderedjson.Object); ok {
			if flag, exists := object.Get("evolve"); exists && flag == true {
				return true
			}
		}
	}
	ws, err := e.workspaces.Get(ctx, session.WorkspaceID)
	return err == nil && cfgForWorkspace(ws).LiveEvolve
}
func (e *Engine) StartLiveEvolver(o BackgroundOptions) (*BackgroundHandle, error) {
	h, clock, done, err := e.newBackground(o)
	if err != nil {
		return nil, err
	}
	// Subscribe before returning; source callers hand start an existing receiver.
	sub := e.o.Events.Subscribe()
	go func() {
		defer done()
		defer sub.Close()
		var mu sync.Mutex
		episodes := map[string]*liveEpisode{}
		for h.ctx.Err() == nil {
			event, err := sub.Recv(h.ctx)
			if err != nil {
				var lag *events.LaggedError
				if errors.As(err, &lag) {
					continue
				}
				return
			}
			status, ok := event.(events.SessionStatus)
			if !ok {
				continue
			}
			switch status.Status {
			case sessionmodel.Running, sessionmodel.Working:
				mu.Lock()
				state := episodes[status.SessionID]
				if state == nil {
					state = &liveEpisode{}
					episodes[status.SessionID] = state
				}
				state.generation++
				mu.Unlock()
			case sessionmodel.Idle:
				if !e.liveWatched(h.ctx, status.SessionID) {
					continue
				}
				mu.Lock()
				state := episodes[status.SessionID]
				if state == nil {
					state = &liveEpisode{}
					episodes[status.SessionID] = state
				}
				state.generation++
				generation := state.generation
				mu.Unlock()
				owned, release, err := e.admit(e.ctx)
				if err != nil {
					return
				}
				h.workers.Add(1)
				var leaveOnce sync.Once
				leaveHandle := func() { leaveOnce.Do(h.workers.Done) }
				id := status.SessionID
				go func() {
					defer release()
					defer leaveHandle()
					for {
						if !backgroundSleep(h.ctx, clock, 30*time.Second) {
							return
						}
						session, err := e.sessions.Get(owned, id)
						if err != nil || session.Status != sessionmodel.Idle || !e.liveWatched(owned, id) {
							return
						}
						mu.Lock()
						state := episodes[id]
						if state == nil || state.generation != generation || state.inFlight {
							mu.Unlock()
							return
						}
						state.inFlight = true
						mu.Unlock()
						// This turn is accepted: handle shutdown cannot cancel its analysis.
						// The engine owns its context and joins it through settlement/retirement.
						leaveHandle()
						_, _ = e.EvolveSession(owned, id)
						mu.Lock()
						state = episodes[id]
						if state == nil {
							mu.Unlock()
							return
						}
						state.inFlight = false
						if state.generation == generation {
							mu.Unlock()
							return
						}
						generation = state.generation
						mu.Unlock()
					}
				}()
			default:
				mu.Lock()
				delete(episodes, status.SessionID)
				mu.Unlock()
			}
		}
	}()
	return h, nil
}
