package vaultdocs

import (
	"context"
	"errors"
	"log/slog"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/vault"
	"sync"
	"sync/atomic"
	"time"
)

// Options borrows the host's actual services. Captured roots retain their raw
// spelling; the host resolves source-environment defaults before construction.
type Options struct {
	Store                      *state.Store
	Vault                      *vault.Engine
	Turns                      *agentrun.Service
	Manager                    *sessionmanager.Manager
	Library                    *contextengine.Library
	Bus                        *events.Bus
	Providers                  *meta.Registry
	Resolver                   *providerresolve.Resolver
	Roles                      *access.RoleChecker
	Trust                      *sessionmanager.TrustStore
	Home, TempDir, ContextRoot string
	// SourceHome retains raw environment presence for skill fallback; provider
	// authority remains bound independently to Manager/Trust's selected Home.
	SourceHome *string
	Logger     *slog.Logger
}
type Service struct {
	parentStop                 func() bool
	hostClosing                atomic.Bool
	ctx                        context.Context
	cancel                     context.CancelFunc
	mu                         sync.Mutex
	closed                     bool
	jobs                       sync.WaitGroup
	closeOnce                  sync.Once
	runsMu                     sync.Mutex
	runs                       map[string]*runEntry
	refineMu                   sync.Mutex
	refines                    map[refineKey]refineEntry
	repo                       *Repository
	store                      *state.Store
	vault                      *vault.Engine
	turns                      *agentrun.Service
	manager                    *sessionmanager.Manager
	library                    *contextengine.Library
	roles                      *access.RoleChecker
	providers                  *meta.Registry
	resolver                   *providerresolve.Resolver
	trust                      *sessionmanager.TrustStore
	home, tempDir, contextRoot string
	sourceHome                 *string
	logger                     *slog.Logger
}
type runEntry struct {
	finalMu sync.Mutex
	run     Run
	cancel  atomic.Bool
	retries agentrun.RetryQueue
	ctx     context.Context
	stop    context.CancelFunc
	persist *runPersister
}

func New(parent context.Context, o Options) (*Service, error) {
	if parent == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Vault == nil || o.Vault.Store() == nil || o.Vault.Store().Pool() != o.Store || o.Library == nil || o.Roles == nil || !o.Roles.UsesStore(o.Store) || o.Manager == nil || !o.Manager.DependenciesMatch(o.Store, o.Bus) || !o.Manager.UsesProviders(o.Providers) || !o.Manager.UsesHome(o.Home) || o.Turns == nil || !o.Turns.UsesManager(o.Manager) || o.Resolver == nil || !o.Resolver.DependenciesMatch(o.Store, o.Providers) || o.Trust == nil || !o.Trust.UsesHome(o.Home) || o.ContextRoot == "" {
		return nil, errors.New("vault docs requires the actual shared host services and captured roots")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	logger := o.Logger
	if logger == nil {
		logger = slog.Default()
	}
	s := &Service{runs: map[string]*runEntry{}, repo: NewRepository(o.Store), store: o.Store, vault: o.Vault, turns: o.Turns, manager: o.Manager, library: o.Library, roles: o.Roles, providers: o.Providers, resolver: o.Resolver, trust: o.Trust, home: o.Home, sourceHome: cloneString(o.SourceHome), tempDir: o.TempDir, contextRoot: o.ContextRoot, logger: logger}
	s.ctx, s.cancel = context.WithCancel(context.WithoutCancel(parent))
	s.mu.Lock()
	s.parentStop = context.AfterFunc(parent, s.Close)
	s.mu.Unlock()
	return s, nil
}
func (s *Service) spawn(fn func()) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	s.jobs.Add(1)
	s.mu.Unlock()
	go func() { defer s.jobs.Done(); fn() }()
	return true
}
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.hostClosing.Store(true)
		if s.parentStop != nil {
			s.parentStop()
		}
		s.cancel()
		s.mu.Unlock()
		s.runsMu.Lock()
		for _, e := range s.runs {
			e.stop()
		}
		s.runsMu.Unlock()
		s.jobs.Wait()
		s.runsMu.Lock()
		persisters := []*runPersister{}
		for _, e := range s.runs {
			if e.persist != nil {
				persisters = append(persisters, e.persist)
			}
		}
		s.runsMu.Unlock()
		for _, p := range persisters {
			p.close()
		}
	})
}
func (s *Service) runContext(id string) context.Context {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	if e := s.runs[id]; e != nil {
		return e.ctx
	}
	ctx, cancel := context.WithCancel(s.ctx)
	cancel()
	return ctx
}
func (s *Service) runControl(id string) (*atomic.Bool, *agentrun.RetryQueue) {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	if e := s.runs[id]; e != nil {
		return &e.cancel, &e.retries
	}
	flag := &atomic.Bool{}
	flag.Store(true)
	return flag, &agentrun.RetryQueue{}
}
func (s *Service) insertRun(ctx context.Context, run Run) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("vault docs service closed")
	}
	s.runsMu.Lock()
	if _, present := s.runs[run.ID]; present {
		s.runsMu.Unlock()
		s.mu.Unlock()
		return core.Error{Kind: core.Conflict, Detail: "docs run ID already active"}
	}
	s.jobs.Add(1)
	defer s.jobs.Done()
	entryCtx, stop := context.WithCancel(s.ctx)
	e := &runEntry{run: cloneRun(run), ctx: entryCtx, stop: stop}
	e.persist = newRunPersister(s.repo, func() *Run {
		v, ok := s.snapshot(run.ID)
		if !ok {
			return nil
		}
		return &v
	}, s.logger)
	s.runs[run.ID] = e
	s.runsMu.Unlock()
	s.mu.Unlock()
	return s.repo.Upsert(ctx, RunToRow(run))
}
func (s *Service) snapshot(id string) (Run, bool) {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	if e := s.runs[id]; e != nil {
		return cloneRun(e.run), true
	}
	return Run{}, false
}
func (s *Service) withRun(id string, fn func(*Run)) {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	if e := s.runs[id]; e != nil && !IsTerminal(e.run.State) && (!s.hostClosing.Load() || e.cancel.Load()) {
		fn(&e.run)
	}
}
func (s *Service) persist(id string) {
	s.runsMu.Lock()
	e := s.runs[id]
	s.runsMu.Unlock()
	if e != nil && e.persist != nil {
		e.persist.signal(nil)
	}
}
func (s *Service) flushRun(ctx context.Context, id string) bool {
	s.runsMu.Lock()
	e := s.runs[id]
	s.runsMu.Unlock()
	if e == nil || e.persist == nil {
		return true
	}
	ack := make(chan struct{})
	if !e.persist.signal(ack) {
		return false
	}
	select {
	case <-ack:
		return true
	case <-ctx.Done():
		return false
	}
}
func (s *Service) finishRun(id, state string, detail *string) {
	s.withRun(id, func(r *Run) {
		r.State = state
		r.Error = cloneString(detail)
		now := chronotime.Now().RFC3339()
		r.FinishedAt = &now
	})
	s.persist(id)
}
func (s *Service) finalizeRun(ctx context.Context, id string) {
	s.runsMu.Lock()
	entry := s.runs[id]
	s.runsMu.Unlock()
	if entry == nil {
		return
	}
	entry.finalMu.Lock()
	defer entry.finalMu.Unlock()
	s.runsMu.Lock()
	current := s.runs[id]
	s.runsMu.Unlock()
	if current != entry {
		return
	}
	cleanup := context.WithoutCancel(ctx)
	flushCtx, cancel := context.WithTimeout(cleanup, 10*time.Second)
	s.flushRun(flushCtx, id)
	cancel()
	run, ok := s.snapshot(id)
	if !ok {
		return
	}
	finalCtx, cancel := context.WithTimeout(cleanup, 10*time.Second)
	e := s.repo.Upsert(finalCtx, RunToRow(run))
	cancel()
	if e != nil {
		s.logger.Warn("vault_docs: final persist failed; retaining live run", "run", id, "error", e)
		return
	}
	s.runsMu.Lock()
	delete(s.runs, id)
	s.runsMu.Unlock()
	entry.stop()
	entry.persist.close()
}
func (s *Service) checkRole(ctx context.Context, u identity.User, ws string, role auth.Role) error {
	return s.roles.Check(ctx, u, ws, role)
}
func (s *Service) writersStageOpen(id string, index uint) bool {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	e := s.runs[id]
	if e == nil {
		return false
	}
	for _, a := range e.run.Agents {
		if a.Index != index && (a.State == "running" || a.State == "pending") {
			return true
		}
	}
	return false
}
func reviewerRetryKey(iteration uint8, index uint) uint { return 10000 + uint(iteration)*10 + index }
func revisionRetryKey(iteration uint8) uint             { return 20000 + uint(iteration) }

func (s *Service) admitOperation() (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "vault docs service closed"}
	}
	s.jobs.Add(1)
	return s.jobs.Done, nil
}
