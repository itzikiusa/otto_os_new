package designassist

import (
	"context"
	"sync"

	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/memory"
	"otto/internal/meta"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sourcetemp"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Options contains borrowed concrete authorities. Temps is a required captured
// source OS/UTF8 pair; Standard may legitimately be empty or non-UTF8. Domain
// construction never discovers a profile, reparses TMPDIR, or starts a producer.
type Options struct {
	Store       *state.Store
	Events      *events.Bus
	Design      *designhall.Service
	Roles       *access.RoleChecker
	Workspaces  *workspaces.Repo
	ProductRepo *productrepo.Repository
	Improve     *improve.Engine
	Memory      *memory.Service
	Manager     *sessionmanager.Manager
	Trust       *sessionmanager.TrustStore
	Runs        *agentrun.Service
	Providers   *meta.Registry
	Resolver    *providerresolve.Resolver
	Home        string
	Temps       *sourcetemp.Roots
}
type Runtime struct {
	o        Options
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	tasks    sync.WaitGroup
	done     chan struct{}
	registry *registryState
}

func New(parent context.Context, o Options) (*Runtime, error) {
	if parent == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Events == nil || o.Design == nil || o.Design.Store() == nil || o.Design.Store().Pool() != o.Store || o.Design.Bus() != o.Events || !o.Roles.UsesStore(o.Store) || !o.Workspaces.UsesStore(o.Store) || !o.ProductRepo.UsesStore(o.Store) || !o.Improve.UsesStore(o.Store) || !o.Improve.UsesEvents(o.Events) || !o.Memory.UsesStore(o.Store) || !o.Manager.DependenciesMatch(o.Store, o.Events) || !o.Manager.UsesProviders(o.Providers) || !o.Manager.UsesHome(o.Home) || !o.Runs.UsesManager(o.Manager) || !o.Resolver.DependenciesMatch(o.Store, o.Providers) || !o.Trust.UsesHome(o.Home) || o.Temps == nil {
		return nil, invalid("design assist requires actual same-state services, shared events/manager/providers and captured roots")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	temps := *o.Temps
	o.Temps = &temps
	ctx, cancel := context.WithCancel(parent)
	return &Runtime{o: o, ctx: ctx, cancel: cancel, registry: processRegistry}, nil
}
func (r *Runtime) admit(ctx context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "design assist runtime is closed"}
	}
	r.tasks.Add(1)
	r.mu.Unlock()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	return owned, func() { stop(); cancel(); r.tasks.Done() }, nil
}

// spawn owns accepted work independently of caller disconnect, while retaining
// trusted context values. Close fences admission, cancels and joins every owner.
func (r *Runtime) spawn(caller context.Context, work func(context.Context)) bool {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return false
	}
	r.tasks.Add(1)
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(context.WithoutCancel(caller))
	stop := context.AfterFunc(r.ctx, cancel)
	go func() { defer r.tasks.Done(); defer cancel(); defer stop(); work(ctx) }()
	return true
}
func (r *Runtime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		r.cancel()
		r.done = make(chan struct{})
		go func() { r.tasks.Wait(); close(r.done) }()
	}
	done := r.done
	r.mu.Unlock()
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (r *Runtime) loadEditable(ctx context.Context, user identity.User, id string, role auth.Role) (designhall.DesignArtifact, error) {
	a, e := r.o.Design.Store().RequireArtifact(ctx, id)
	if e != nil {
		return a, e
	}
	if e = r.o.Roles.Check(ctx, user, a.WorkspaceID, role); e != nil {
		return a, e
	}
	return a, nil
}
func (r *Runtime) ListTurns(ctx context.Context, user identity.User, id string) ([]Turn, error) {
	ctx, done, e := r.admit(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	a, e := r.loadEditable(ctx, user, id, auth.Viewer)
	if e != nil {
		return nil, e
	}
	return r.registry.turnsFor(a.ID), nil
}
func (r *Runtime) assemble(ctx context.Context, user identity.User, a designhall.DesignArtifact, refs []string, prompt string, selection []byte, mode Mode) (Assembled, error) {
	g, e := assembleGraph(ctx, r.o.Design, r.o.Roles, user, a, refs, prompt, selection, mode)
	if e != nil {
		return Assembled{}, e
	}
	return completeContext(ctx, r.o.Design, r.o.ProductRepo, r.o.Improve, r.o.Memory, g)
}
func (r *Runtime) emitTurn(t Turn) {
	_, _ = r.o.Events.Publish(events.DesignAssistUpdated{WorkspaceID: t.WorkspaceID, ArtifactID: t.ArtifactID, TurnID: t.TurnID, Status: t.Status, Mode: t.Mode, Branch: t.Branch, SessionID: copyPtr(t.SessionID), VersionID: copyPtr(t.VersionID), Error: copyPtr(t.Error)})
}
