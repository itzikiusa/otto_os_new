// Package githttp ports Git's authorized HTTP boundary. Only implemented
// method/path pairs are registered; daemon composition supplies real services.
package githttp

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/secrets"
	"otto/internal/workspaces"
	"sync"
	"time"
)

type Policy interface {
	Authorize(*http.Request, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
}
type Options struct {
	Store           *gitservice.Store
	Workspaces      *workspaces.Repo
	Secrets         secrets.SecretStore
	Events          *events.Bus
	Resolve         func(*http.Request) (auth.Context, error)
	Policy          Policy
	LocalOptions    gitservice.Options
	HistoryRead     gitservice.InstalledHistoryRead
	StatusRead      gitservice.InstalledStatusRead
	DiffRead        gitservice.InstalledDiffRead
	BlameRead       gitservice.InstalledBlameRead
	UnstageWorker   gitservice.InstalledUnstage
	StageWorker     gitservice.InstalledStage
	LocalRefsWorker gitservice.InstalledLocalRefs
	CheckoutWorker  gitservice.InstalledCheckout
	StashWorker     gitservice.InstalledStash
	HunkWorker      gitservice.InstalledHunk
	CommitWorker    gitservice.InstalledCommit
	Lifecycle       context.Context
	ProviderFactory func(gitservice.Account, string) (gitservice.GitProvider, error)
	Proof           ProofHost
	WatchOpen       func([]string, func(gitservice.WatchBatch)) (gitservice.WatchStream, error)
}
type statusEntry struct {
	generation uint64
	at         time.Time
	body       []byte
	running    bool
	done       chan struct{}
	cancel     context.CancelFunc
	waiters    int
	err        error
}
type route struct {
	method, pattern string
	handler         func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)
}
type Handler struct {
	o                 Options
	routes            []route
	diffs             *diffMemo
	prDiffs           *prDiffMemo
	collaboratorsMemo map[string]collaboratorSlot
	mu                sync.Mutex
	locals            map[string]*gitservice.LocalGit
	locks             map[string]*sync.Mutex
	remoteLocks       map[string]*sync.Mutex
	fetchDone         map[string]time.Time
	status            map[string]*statusEntry
	generation        map[string]uint64
	statusTouched     map[string]time.Time
	lifecycle         context.Context
	cancel            context.CancelFunc
	tasks             sync.WaitGroup
	closed            bool
	watchers          *gitservice.RepoWatchers
	statusDuration    map[string]time.Duration
	overviewSubBudget time.Duration
}

func New(o Options) (*Handler, error) {
	if o.Store == nil || o.Workspaces == nil || o.Secrets == nil || o.Resolve == nil || o.Policy == nil || o.Events == nil {
		return nil, errors.New("githttp: actual store, workspaces, secret store, event bus, authentication resolver and request policy are required")
	}
	parent := o.Lifecycle
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	h := &Handler{o: o, locals: map[string]*gitservice.LocalGit{}, locks: map[string]*sync.Mutex{}, status: map[string]*statusEntry{}, generation: map[string]uint64{}, lifecycle: ctx, cancel: cancel}
	h.statusTouched = map[string]time.Time{}
	h.statusDuration = map[string]time.Duration{}
	h.remoteLocks = map[string]*sync.Mutex{}
	h.fetchDone = map[string]time.Time{}
	h.diffs = newDiffMemo()
	h.prDiffs = newPRDiffMemo()
	h.collaboratorsMemo = map[string]collaboratorSlot{}
	h.tasks.Add(1)
	go func() {
		defer h.tasks.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				h.diffs.sweep(now)
				h.prDiffs.sweep(now)
			}
		}
	}()
	h.watchers = gitservice.NewRepoWatchers(ctx, gitservice.WatchOptions{Open: o.WatchOpen, LastStatus: func(id string) time.Duration { h.mu.Lock(); defer h.mu.Unlock(); return h.statusDuration[id] }, Emit: func(change gitservice.WatchChange) {
		h.invalidate(change.RepoID)
		event := events.RepoStatusChanged{WorkspaceID: change.WorkspaceID, RepoID: change.RepoID}
		if change.Paths != nil {
			paths := events.List[string](*change.Paths)
			event.Paths = &paths
		}
		_, _ = o.Events.Publish(event)
	}})
	h.register()
	return h, nil
}
func (h *Handler) Close() {
	h.mu.Lock()
	h.closed = true
	h.cancel()
	locals := make([]*gitservice.LocalGit, 0, len(h.locals))
	for _, local := range h.locals {
		locals = append(locals, local)
	}
	h.mu.Unlock()
	h.watchers.Close()
	for _, local := range locals {
		local.Close()
	}
	h.tasks.Wait()
}
func (h *Handler) local(repo gitservice.Repo, person bool) *gitservice.LocalGit {
	key := repo.ID + ":agent"
	if person {
		key = repo.ID + ":person"
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if existing := h.locals[key]; existing != nil {
		return existing
	}
	options := h.o.LocalOptions
	options.Lifecycle = h.lifecycle
	options.PersonInitiated = person
	options.InstalledHistoryRead = h.o.HistoryRead
	options.InstalledStatusRead = h.o.StatusRead
	options.InstalledDiffRead = h.o.DiffRead
	options.InstalledBlameRead = h.o.BlameRead
	options.InstalledUnstage = h.o.UnstageWorker
	options.InstalledStage = h.o.StageWorker
	options.InstalledLocalRefs = h.o.LocalRefsWorker
	options.InstalledCheckout = h.o.CheckoutWorker
	options.InstalledStash = h.o.StashWorker
	options.InstalledHunk = h.o.HunkWorker
	options.InstalledCommit = h.o.CommitWorker
	local := gitservice.New(repo.Path, options)
	h.locals[key] = local
	return local
}
func (h *Handler) repoLock(id string) *sync.Mutex {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.locks[id] == nil {
		h.locks[id] = &sync.Mutex{}
	}
	return h.locks[id]
}
func (h *Handler) statusGeneration(id string) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.generation[id]
}
func (h *Handler) invalidate(id string) {
	h.mu.Lock()
	h.touchStatusLocked(id)
	h.generation[id]++
	if item := h.status[id]; item != nil {
		item.body = nil
		item.at = time.Time{}
	}
	h.mu.Unlock()
}

func (h *Handler) remoteLock(id string) *sync.Mutex {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.remoteLocks[id] == nil {
		h.remoteLocks[id] = &sync.Mutex{}
	}
	return h.remoteLocks[id]
}

func (h *Handler) touchStatusLocked(id string) {
	if _, ok := h.statusTouched[id]; !ok && len(h.statusTouched) > 256 {
		for key, at := range h.statusTouched {
			entry := h.status[key]
			if time.Since(at) >= 10*time.Minute && (entry == nil || !entry.running) {
				delete(h.statusTouched, key)
				delete(h.status, key)
				delete(h.generation, key)
				delete(h.statusDuration, key)
			}
		}
	}
	h.statusTouched[id] = time.Now()
}

func (h *Handler) touchWatcher(repo gitservice.Repo, git *gitservice.LocalGit) {
	_ = h.watchers.Touch(repo.ID, repo.WorkspaceID, repo.Path, git.GitDirectory())
}
