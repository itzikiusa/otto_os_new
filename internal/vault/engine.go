package vault

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/user"
	"otto/internal/core"
	"otto/internal/secretpaths"
	"otto/internal/state"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Options struct {
	Home            *string
	Policy          *secretpaths.ProtectedSet
	DisableWatch    bool
	Logger          *slog.Logger
	ProjectNoteBody NoteBodyProjector
	ProjectGraph    GraphProjector
}
type vaultCells struct{ generation, graph, lastScan atomic.Int64 }
type Engine struct {
	store           *Store
	prep            *preparation
	options         Options
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	closed          bool
	tasks           sync.WaitGroup
	indexes         map[int64]*indexState
	cells           map[int64]*vaultCells
	scans           map[int64]chan struct{}
	writes          map[string]chan struct{}
	pending         map[int64]bool
	quiet           map[int64]bool
	ftsState        atomic.Uint32
	ftsMu           sync.Mutex
	ftsFailed       time.Time
	statusCounts    map[int64]statusCountsEntry
	backlinkContext map[backlinkKey]backlinkContextEntry
	graphCache      map[int64]graphCacheEntry
	watches         map[int64]*vaultWatch
	watchStarting   map[int64]bool
	// Mirrors the source test pause after the physical move; nil in production.
	renameHook func()
	okfHook    func()
	scanHook   func(*WalkResult)
}

func New(parent context.Context, pool *state.Store, options ...Options) (*Engine, error) {
	if parent == nil || pool == nil {
		return nil, errors.New("Vault requires an owning context and actual state store")
	}
	o := Options{}
	if len(options) > 0 {
		o = options[0]
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(parent)
	return &Engine{store: NewStore(pool), prep: newPreparation(), options: o, ctx: ctx, cancel: cancel, indexes: map[int64]*indexState{}, cells: map[int64]*vaultCells{}, scans: map[int64]chan struct{}{}, writes: map[string]chan struct{}{}, pending: map[int64]bool{}, quiet: map[int64]bool{}}, nil
}
func (e *Engine) Store() *Store { return e.store }
func (e *Engine) admit() (func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, core.Error{Kind: core.Conflict, Detail: "Vault engine is closed"}
	}
	e.tasks.Add(1)
	return e.tasks.Done, nil
}

// Close stops background scan admission and joins accepted work before the host
// closes its borrowed Store. Accepted foreground operations retain caller scope.
func (e *Engine) Close() {
	e.mu.Lock()
	e.closed = true
	e.cancel()
	watches := e.watches
	e.watches = nil
	e.mu.Unlock()
	for _, watch := range watches {
		watch.stop()
	}
	e.tasks.Wait()
}
func (e *Engine) policy() *secretpaths.ProtectedSet {
	if e.options.Policy != nil {
		return e.options.Policy
	}
	return secretpaths.Current()
}
func (e *Engine) home() string {
	if e.options.Home != nil {
		return *e.options.Home
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	if u, err := user.Current(); err == nil {
		return u.HomeDir
	}
	return "/tmp"
}
func (e *Engine) expandTilde(raw string) string {
	if raw == "~" {
		return e.home()
	}
	if strings.HasPrefix(raw, "~/") {
		return strings.TrimRight(e.home(), "/") + "/" + raw[2:]
	}
	return raw
}
func canonical(path string) (string, error) { return canonicalPlatform(path) }
func slug(s string) string {
	var out strings.Builder
	dash := false
	for _, c := range sourceLower(s) {
		if alphanumeric(c) {
			out.WriteRune(c)
			dash = false
		} else if !dash {
			out.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(out.String(), "-")
}
func (e *Engine) VetSharedRoot(raw string) (string, error) {
	expanded := e.expandTilde(strings.TrimSpace(raw))
	p := secretpaths.CanonicalizeProspective(expanded)
	if p == nil {
		return "", core.Error{Kind: core.Invalid, Detail: "vault root must be an absolute path without `..`: " + raw}
	}
	if why := e.policy().SubtreeRootDenial(*p); why != nil {
		return "", core.Error{Kind: core.Forbidden, Detail: *why + "; only the root user can register this vault root"}
	}
	return *p, nil
}
func (e *Engine) Register(ctx context.Context, ws, name string, root *string, okf bool) (VaultRec, error) {
	return e.RegisterAs(ctx, ws, name, root, okf, true)
}
func (e *Engine) RegisterAs(ctx context.Context, ws, name string, root *string, okf, unrestricted bool) (VaultRec, error) {
	done, err := e.admit()
	if err != nil {
		return VaultRec{}, err
	}
	defer done()
	name = strings.TrimSpace(name)
	if name == "" {
		return VaultRec{}, core.Error{Kind: core.Invalid, Detail: "vault name is required"}
	}
	var path string
	if root != nil && strings.TrimSpace(*root) != "" {
		if !unrestricted {
			if _, err = e.VetSharedRoot(*root); err != nil {
				return VaultRec{}, err
			}
		}
		path = e.expandTilde(strings.TrimSpace(*root))
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return VaultRec{}, core.Error{Kind: core.Invalid, Detail: "not a directory: " + path}
		}
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			if err = os.MkdirAll(path, 0755); err != nil {
				return VaultRec{}, core.Error{Kind: core.Invalid, Detail: "create " + path + ": " + err.Error()}
			}
		}
	} else {
		path = joinPath(joinPath(joinPath(e.home(), ".otto"), "vault"), slug(name))
		if err = os.MkdirAll(path, 0755); err != nil {
			return VaultRec{}, core.Error{Kind: core.Internal, Detail: "create vault dir: " + err.Error()}
		}
	}
	path, err = canonical(path)
	if err != nil {
		return VaultRec{}, core.Error{Kind: core.Invalid, Detail: "vault root: " + err.Error()}
	}
	if !unrestricted {
		if _, err = e.VetSharedRoot(path); err != nil {
			return VaultRec{}, err
		}
	}
	id, err := e.store.CreateVault(ctx, ws, name, path, okf)
	if err != nil {
		return VaultRec{}, err
	}
	e.KickScan(id)
	return e.store.GetVault(ctx, id)
}
func (e *Engine) List(ctx context.Context, ws string) ([]VaultRec, error) {
	done, err := e.admit()
	if err != nil {
		return nil, err
	}
	defer done()
	return e.store.ListVaults(ctx)
}
func (e *Engine) getScoped(ctx context.Context, ws string, id int64) (VaultRec, error) {
	return e.store.GetVaultMetadata(ctx, id)
}
func (e *Engine) GetScoped(ctx context.Context, ws string, id int64) (VaultRec, error) {
	done, err := e.admit()
	if err != nil {
		return VaultRec{}, err
	}
	defer done()
	return e.getScoped(ctx, ws, id)
}
func (e *Engine) Patch(ctx context.Context, ws string, id int64, name *string, okf *bool) (VaultRec, error) {
	done, err := e.admit()
	if err != nil {
		return VaultRec{}, err
	}
	defer done()
	if _, err = e.getScoped(ctx, ws, id); err != nil {
		return VaultRec{}, err
	}
	if err = e.store.PatchVault(ctx, id, name, okf); err != nil {
		return VaultRec{}, err
	}
	return e.store.GetVault(ctx, id)
}
func takeGate(ctx context.Context, g chan struct{}) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case g <- struct{}{}:
		return func() { <-g }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (e *Engine) writeLock(root string) chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	if g := e.writes[root]; g != nil {
		return g
	}
	g := make(chan struct{}, 1)
	e.writes[root] = g
	return g
}
func (e *Engine) scanLock(id int64) chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	if g := e.scans[id]; g != nil {
		return g
	}
	g := make(chan struct{}, 1)
	e.scans[id] = g
	return g
}
func (e *Engine) indexState(id int64) *indexState {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s := e.indexes[id]; s != nil {
		return s
	}
	s := newIndexState()
	e.indexes[id] = s
	return s
}
func (e *Engine) vaultCells(id int64) *vaultCells {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.cells[id]; c != nil {
		return c
	}
	c := &vaultCells{}
	c.generation.Store(time.Now().UnixNano())
	c.graph.Store(time.Now().UnixNano())
	e.cells[id] = c
	return c
}
func (e *Engine) generation(id int64) *atomic.Int64      { return &e.vaultCells(id).generation }
func (e *Engine) graphGeneration(id int64) *atomic.Int64 { return &e.vaultCells(id).graph }
func (e *Engine) lastScan(id int64) *atomic.Int64        { return &e.vaultCells(id).lastScan }
func (e *Engine) Unregister(ctx context.Context, ws string, id int64) error {
	done, err := e.admit()
	if err != nil {
		return err
	}
	defer done()
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return err
	}
	unlock, err := takeGate(ctx, e.writeLock(v.RootPath))
	if err != nil {
		return err
	}
	defer unlock()
	s := e.indexState(id)
	unpublish, err := s.lockPublication(ctx)
	if err != nil {
		return err
	}
	defer unpublish()
	if err = e.store.DeleteVault(ctx, id); err != nil {
		return err
	}
	s.retire()
	e.stopWatch(id)
	e.mu.Lock()
	delete(e.indexes, id)
	delete(e.cells, id)
	delete(e.statusCounts, id)
	delete(e.graphCache, id)
	e.mu.Unlock()
	return nil
}
func (e *Engine) ftsReady(ctx context.Context) bool {
	switch e.ftsState.Load() {
	case 1:
		return true
	case 2:
		return false
	}
	e.ftsMu.Lock()
	defer e.ftsMu.Unlock()
	switch e.ftsState.Load() {
	case 1:
		return true
	case 2:
		return false
	}
	if !e.ftsFailed.IsZero() && time.Since(e.ftsFailed) < 30*time.Second {
		return false
	}
	ok, err := e.store.tryEnsureFTS(ctx)
	if err != nil {
		e.ftsFailed = time.Now()
		e.options.Logger.Warn("vault FTS probe failed; retrying later", "error", err)
		return false
	}
	if ok {
		e.ftsState.Store(1)
		e.mu.Lock()
		for _, c := range e.cells {
			c.lastScan.Store(0)
		}
		e.mu.Unlock()
	} else {
		e.ftsState.Store(2)
	}
	return ok
}
func (e *Engine) ftsIndexing(ctx context.Context) FtsIndexing {
	if e.ftsReady(ctx) {
		return FtsEnabled
	}
	if e.ftsState.Load() == 2 {
		return FtsUnavailable
	}
	return FtsRetry
}
func (e *Engine) KickScan(id int64) bool {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return false
	}
	if _, active := e.pending[id]; active {
		e.pending[id] = true
		e.mu.Unlock()
		return true
	}
	e.pending[id] = false
	e.tasks.Add(1)
	e.mu.Unlock()
	go func() {
		defer e.tasks.Done()
		for {
			_ = e.scan(e.ctx, id)
			e.mu.Lock()
			rerun := e.pending[id] && !e.closed
			if rerun {
				e.pending[id] = false
			} else {
				delete(e.pending, id)
			}
			e.mu.Unlock()
			if !rerun {
				return
			}
		}
	}()
	return true
}
func (e *Engine) EnsureFresh(id int64) {
	e.ensureWatch(id)
	if time.Now().Unix()-e.lastScan(id).Load() > e.staleAfter(id) {
		e.KickScan(id)
	}
}
