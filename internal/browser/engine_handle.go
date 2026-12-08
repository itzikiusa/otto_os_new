package browser

import (
	"context"
	"errors"
	"otto/internal/netguard"
	"otto/internal/sqlast"
	"reflect"
	"sync"
	"time"
)

type EngineHandleOptions struct {
	ConfiguredBinary *string
	DataDir          string
	Parser           sqlast.HTMLParser
	Guard            *netguard.Guard
	Cache            *PageCache
	Paths            DiscoveryPaths
}
type LoginResult struct {
	LoggedIn bool   `json:"logged_in"`
	Engine   string `json:"engine"`
}
type ownedBrowserService struct {
	service *Service
	queries *QueryService
	close   func() error
}
type EngineHandle struct {
	options             EngineHandleOptions
	cache               *PageCache
	ctx                 context.Context
	cancel              context.CancelFunc
	mu                  contextMutex
	slot                *ownedBrowserService
	lastUsed            time.Time
	inFlight            uint64
	closed              bool
	checking            bool
	active              sync.WaitGroup
	timerTasks          sync.WaitGroup
	closeMu             sync.Mutex
	failedClose         []*ownedBrowserService
	now                 func() time.Time
	idleCheck, idleStop time.Duration
	factory             func(context.Context) (*ownedBrowserService, error)
}

func NewEngineHandle(o EngineHandleOptions) (*EngineHandle, error) {
	if o.Parser == nil || (reflect.ValueOf(o.Parser).Kind() == reflect.Pointer && reflect.ValueOf(o.Parser).IsNil()) || o.Guard == nil || o.DataDir == "" || o.Paths.Env == nil {
		return nil, errors.New("browser engine handle requires parser, netguard, data directory and captured environment")
	}
	if o.ConfiguredBinary != nil {
		v := *o.ConfiguredBinary
		o.ConfiguredBinary = &v
	}
	o.Paths.Env = append([]string{}, o.Paths.Env...)
	if o.Paths.FixedBins != nil {
		o.Paths.FixedBins = append([]string{}, o.Paths.FixedBins...)
	}
	cache := o.Cache
	if cache == nil {
		cache = NewPageCache()
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &EngineHandle{options: o, cache: cache, ctx: ctx, cancel: cancel, now: time.Now, idleCheck: time.Minute, idleStop: 15 * time.Minute}
	h.factory = h.start
	return h, nil
}

type sidecarBackedEngine struct {
	*LightpandaEngine
	process *LightpandaProcess
}

func (e *sidecarBackedEngine) OwnsProcess() bool { return true }
func (h *EngineHandle) start(ctx context.Context) (*ownedBrowserService, error) {
	extractor, err := NewParserExtractor(h.options.Parser)
	if err != nil {
		return nil, err
	}
	fallback, err := NewFallback(h.options.Guard, extractor)
	if err != nil {
		return nil, err
	}
	var primary Engine = fallback
	var sidecar *LightpandaProcess
	if binary := LocateLightpanda(h.options.ConfiguredBinary, h.options.Paths); binary != "" {
		sidecar, err = StartLightpanda(ctx, binary, h.options.DataDir, h.options.Paths.Env)
		if err == nil {
			engine, e := NewLightpandaEngine(CDPOptions{URL: sidecar.CDPURL(), Guard: h.options.Guard, Parser: h.options.Parser})
			if e != nil {
				sidecar.Close()
				fallback.Close()
				return nil, e
			}
			primary = &sidecarBackedEngine{engine, sidecar}
		} else if ctx.Err() != nil {
			fallback.Close()
			return nil, context.Cause(ctx)
		}
	}
	service, err := NewService(primary, fallback, h.cache)
	if err != nil {
		if sidecar != nil {
			sidecar.Close()
		}
		fallback.Close()
		return nil, err
	}
	query, err := NewQueryService(service, extractor)
	if err != nil {
		if sidecar != nil {
			sidecar.Close()
		}
		fallback.Close()
		return nil, err
	}
	return &ownedBrowserService{service: service, queries: query, close: func() error {
		fallback.Close()
		if sidecar != nil {
			return sidecar.Close()
		}
		return nil
	}}, nil
}

type browserLease struct {
	handle *EngineHandle
	owned  *ownedBrowserService
	ctx    context.Context
	cancel context.CancelFunc
	stop   func() bool
	once   sync.Once
}

func (h *EngineHandle) lease(parent context.Context) (*browserLease, error) {
	if parent.Err() != nil {
		return nil, context.Cause(parent)
	}
	if h.ctx.Err() != nil {
		return nil, ErrReaderClosed
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(h.ctx, cancel)
	if err := h.mu.lockContext(ctx); err != nil {
		stop()
		cancel()
		return nil, err
	}
	if h.closed || h.ctx.Err() != nil {
		h.mu.Unlock()
		stop()
		cancel()
		return nil, ErrReaderClosed
	}
	if h.slot == nil {
		owned, err := h.factory(ctx)
		if err != nil {
			stop()
			cancel()
			h.mu.Unlock()
			return nil, err
		}
		if ctx.Err() != nil {
			if owned != nil {
				if err := owned.close(); err != nil {
					h.failedClose = append(h.failedClose, owned)
				}
			}
			stop()
			cancel()
			h.mu.Unlock()
			return nil, context.Cause(ctx)
		}
		h.slot = owned
		if owned.service.HasSidecar() && !h.checking {
			h.checking = true
			h.timerTasks.Add(1)
			go h.idleLoop()
		}
	}
	h.inFlight++
	h.active.Add(1)
	h.lastUsed = h.now()
	owned := h.slot
	h.mu.Unlock()
	return &browserLease{handle: h, owned: owned, ctx: ctx, cancel: cancel, stop: stop}, nil
}
func (l *browserLease) release() {
	l.once.Do(func() {
		l.stop()
		l.cancel()
		l.handle.mu.Lock()
		l.handle.lastUsed = l.handle.now()
		l.handle.inFlight--
		l.handle.mu.Unlock()
		l.handle.active.Done()
	})
}
func (h *EngineHandle) PageShared(ctx context.Context, scope, url string, fresh bool) (Page, error) {
	lease, err := h.lease(ctx)
	if err != nil {
		return Page{}, err
	}
	defer lease.release()
	return lease.owned.service.PageShared(lease.ctx, scope, url, fresh)
}
func (h *EngineHandle) QueryShared(ctx context.Context, scope, url, selector string, fresh bool) ([]MatchedNode, error) {
	lease, err := h.lease(ctx)
	if err != nil {
		return nil, err
	}
	defer lease.release()
	return lease.owned.queries.QueryShared(lease.ctx, scope, url, selector, fresh)
}
func (h *EngineHandle) Login(ctx context.Context, url, username, password string) (LoginResult, error) {
	lease, err := h.lease(ctx)
	if err != nil {
		return LoginResult{}, err
	}
	defer lease.release()
	ok, err := lease.owned.service.Login(lease.ctx, url, username, password)
	if err != nil {
		return LoginResult{}, err
	}
	return LoginResult{ok, lease.owned.service.EngineName()}, nil
}
func (h *EngineHandle) idleLoop() {
	defer h.timerTasks.Done()
	timer := time.NewTicker(h.idleCheck)
	defer timer.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-timer.C:
			if h.stopIfIdle(h.now(), h.idleStop) {
				return
			}
		}
	}
}
func (h *EngineHandle) stopIfIdle(now time.Time, idle time.Duration) bool {
	h.mu.Lock()
	stop := h.slot == nil || h.inFlight == 0 && now.Sub(h.lastUsed) >= idle
	var retired *ownedBrowserService
	if stop {
		retired = h.slot
		h.slot = nil
		h.checking = false
	}
	h.mu.Unlock()
	if retired != nil {
		if err := retired.close(); err != nil {
			h.mu.Lock()
			h.failedClose = append(h.failedClose, retired)
			h.mu.Unlock()
		}
	}
	return stop
}

// Close fences admission once, but a failed original service cleanup remains
// owned and can be retried. Only a proven successful join releases that handle.
func (h *EngineHandle) Close() error {
	h.closeMu.Lock()
	defer h.closeMu.Unlock()
	h.cancel()
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.active.Wait()
	h.timerTasks.Wait()
	h.mu.Lock()
	owners := append([]*ownedBrowserService{}, h.failedClose...)
	h.failedClose = nil
	active := h.slot
	h.mu.Unlock()
	if active != nil {
		owners = append(owners, active)
	}
	var result error
	for _, owner := range owners {
		if err := owner.close(); err != nil {
			result = errors.Join(result, err)
			if owner != active {
				h.mu.Lock()
				h.failedClose = append(h.failedClose, owner)
				h.mu.Unlock()
			}
			continue
		}
		if owner == active {
			h.mu.Lock()
			if h.slot == owner {
				h.slot = nil
			}
			h.mu.Unlock()
		}
	}
	return result
}
