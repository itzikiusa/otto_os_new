package skillreview

import (
	"context"
	"errors"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/skillstatic"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"sync/atomic"
)

type RuntimeOptions struct {
	Store                    *state.Store
	Reviews                  *skillrepo.Reviews
	Workspaces               *workspaces.Repo
	Roles                    *access.RoleChecker
	Manager                  *sessionmanager.Manager
	Turns                    *agentrun.Service
	Orchestrator             *orchestrator.Orchestrator
	Registry                 *meta.Registry
	Resolver                 *providerresolve.Resolver
	Library                  *contextengine.Library
	Trust                    *sessionmanager.TrustStore
	Events                   *events.Bus
	Home, CodexHome, TempDir string
	Roots                    transcript.RootsEnv
}
type attempt struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	key    string
	flag   atomic.Bool
}
type Runtime struct {
	o             RuntimeOptions
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	closed        bool
	tasks         sync.WaitGroup
	done          chan struct{}
	attempts      map[string]map[*attempt]bool
	leases        map[string]*attempt
	beforeRun     func()
	beforeSummary func()
}

func NewRuntime(parent context.Context, o RuntimeOptions) (*Runtime, error) {
	if parent == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Reviews == nil || !o.Reviews.UsesStore(o.Store) || o.Workspaces == nil || !o.Workspaces.UsesStore(o.Store) || o.Roles == nil || !o.Roles.UsesStore(o.Store) || o.Manager == nil || !o.Manager.DependenciesMatch(o.Store, o.Events) || !o.Manager.UsesProviders(o.Registry) || !o.Manager.UsesHome(o.Home) || o.Turns == nil || !o.Turns.UsesManager(o.Manager) || o.Orchestrator == nil || o.Registry == nil || o.Resolver == nil || !o.Resolver.DependenciesMatch(o.Store, o.Registry) || o.Library == nil || o.Trust == nil || !o.Trust.UsesHome(o.Home) || o.Events == nil || o.Home == "" || o.TempDir == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: "skill review runtime requires actual shared state, repositories, manager, turns, orchestrator, providers, library, trust, events and captured roots"}
	}
	ctx, cancel := context.WithCancel(parent)
	return &Runtime{o: o, ctx: ctx, cancel: cancel, attempts: map[string]map[*attempt]bool{}, leases: map[string]*attempt{}}, nil
}
func (r *Runtime) admit(parent context.Context) (context.Context, func(), error) {
	if e := parent.Err(); e != nil {
		return nil, nil, e
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return nil, nil, errors.New("skill review runtime closed")
	}
	r.tasks.Add(1)
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() { defer close(done); cancel() })
	return ctx, func() {
		if !stop() {
			<-done
		}
		cancel()
		r.tasks.Done()
	}, nil
}
func (r *Runtime) Close(ctx context.Context) error {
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
func (r *Runtime) UsesStore(s *state.Store) bool { return r != nil && s != nil && r.o.Store == s }
func (r *Runtime) UsesEvents(b *events.Bus) bool { return r != nil && b != nil && r.o.Events == b }
func (r *Runtime) packages() PackageRoots {
	return PackageRoots{Library: r.o.Library, Home: r.o.Home, CodexHome: r.o.CodexHome, TempDir: r.o.TempDir}
}
func (r *Runtime) register(id string) *attempt {
	ctx, cancel := context.WithCancel(r.ctx)
	a := &attempt{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	r.mu.Lock()
	if r.attempts[id] == nil {
		r.attempts[id] = map[*attempt]bool{}
	}
	r.attempts[id][a] = true
	r.tasks.Add(1)
	r.mu.Unlock()
	return a
}
func (r *Runtime) retire(id string, a *attempt) {
	a.cancel()
	r.mu.Lock()
	delete(r.attempts[id], a)
	if len(r.attempts[id]) == 0 {
		delete(r.attempts, id)
	}
	if r.leases[a.key] == a {
		delete(r.leases, a.key)
	}
	close(a.done)
	r.mu.Unlock()
	r.tasks.Done()
}
func (r *Runtime) signal(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for a := range r.attempts[id] {
		a.flag.Store(true)
	}
}
func (r *Runtime) Wait(ctx context.Context, id string) error {
	for {
		r.mu.Lock()
		var done chan struct{}
		for a := range r.attempts[id] {
			done = a.done
			break
		}
		r.mu.Unlock()
		if done == nil {
			return nil
		}
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
func (r *Runtime) emit(workspace, id, status string) {
	_, _ = r.o.Events.Publish(events.SkillReviewUpdated{WorkspaceID: workspace, ReviewID: id, Status: status})
}
func (r *Runtime) Start(ctx context.Context, user identity.User, workspace string, q skillmodel.StartSkillReviewReq) (skillmodel.SkillReview, error) {
	ctx, release, e := r.admit(ctx)
	if e != nil {
		return skillmodel.SkillReview{}, e
	}
	defer release()
	if e = r.o.Roles.Check(ctx, user, workspace, auth.Editor); e != nil {
		return skillmodel.SkillReview{}, e
	}
	if strings.TrimSpace(q.SkillName) == "" {
		return skillmodel.SkillReview{}, core.Error{Kind: core.Invalid, Detail: "skill_name is required"}
	}
	source := "library"
	switch q.SkillSource {
	case "bundled", "claude", "codex", "agy":
		source = q.SkillSource
	}
	staged, e := r.packages().Stage(q.SkillName, source)
	if e != nil {
		return skillmodel.SkillReview{}, e
	}
	_ = staged.Close()
	providers := []string{}
	mode := "static"
	if q.AgentMode != "static" && len(q.Providers) > 0 {
		mode = "agents"
		providers = append(providers, q.Providers...)
	}
	ws, e := r.o.Workspaces.Get(ctx, workspace)
	if e != nil {
		return skillmodel.SkillReview{}, e
	}
	instructions := strings.TrimSpace(q.Instructions)
	v, e := r.o.Reviews.Create(ctx, workspace, q.SkillName, source, mode, instructions, &user.ID)
	if e != nil {
		return v, e
	}
	a := r.register(v.ID)
	go func() {
		defer r.retire(v.ID, a)
		if r.beforeRun != nil {
			r.beforeRun()
		}
		e := r.runReview(a.ctx, &a.flag, v, ws, user, providers)
		status := "done"
		if a.flag.Load() || a.ctx.Err() != nil {
			status = "cancelled"
		} else if e != nil {
			status = "error"
		}
		var detail *string
		if e != nil {
			s := e.Error()
			detail = &s
		}
		settle := context.WithoutCancel(a.ctx)
		_ = r.o.Reviews.SetStatus(settle, v.ID, status, detail)
		r.emit(v.WorkspaceID, v.ID, status)
	}()
	return v, nil
}
func (r *Runtime) runReview(ctx context.Context, flag *atomic.Bool, v skillmodel.SkillReview, ws workspaces.Workspace, user identity.User, providers []string) error {
	if ctx.Err() != nil {
		return nil
	}
	stage, e := r.packages().Stage(v.SkillName, v.SkillSource)
	if e != nil {
		return e
	}
	defer stage.Close()
	report := skillstatic.Review(stage.Path)
	if e = r.o.Reviews.SetStatic(ctx, v.ID, report); e != nil {
		return e
	}
	r.emit(v.WorkspaceID, v.ID, "running")
	if len(providers) == 0 {
		return nil
	}
	return r.runReviewAgents(ctx, flag, v, ws, user, providers, stage.Path, report)
}
func (r *Runtime) Get(ctx context.Context, user identity.User, id string) (skillmodel.SkillReview, error) {
	ctx, release, e := r.admit(ctx)
	if e != nil {
		return skillmodel.SkillReview{}, e
	}
	defer release()
	v, e := r.o.Reviews.Get(ctx, id)
	if e == nil {
		e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Viewer)
	}
	return v, e
}
func (r *Runtime) List(ctx context.Context, user identity.User, workspace string) ([]skillmodel.SkillReview, error) {
	ctx, release, e := r.admit(ctx)
	if e != nil {
		return nil, e
	}
	defer release()
	if e = r.o.Roles.Check(ctx, user, workspace, auth.Viewer); e != nil {
		return nil, e
	}
	return r.o.Reviews.List(ctx, workspace)
}
func (r *Runtime) archiveReview(ctx context.Context, v skillmodel.SkillReview) {
	for _, a := range v.Agents {
		if a.SessionID != nil {
			_, _ = r.o.Manager.Archive(ctx, *a.SessionID)
		}
	}
	if v.FixAgent != nil && v.FixAgent.SessionID != nil {
		_, _ = r.o.Manager.Archive(ctx, *v.FixAgent.SessionID)
	}
}
func (r *Runtime) Cancel(ctx context.Context, user identity.User, id string) (skillmodel.SkillReview, error) {
	ctx, release, e := r.admit(ctx)
	if e != nil {
		return skillmodel.SkillReview{}, e
	}
	defer release()
	v, e := r.o.Reviews.Get(ctx, id)
	if e != nil {
		return v, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Editor); e != nil {
		return v, e
	}
	note := "Cancelled by user"
	if e = r.o.Reviews.SetStatus(ctx, id, "cancelled", &note); e != nil {
		return v, e
	}
	r.signal(id)
	r.archiveReview(ctx, v)
	_ = r.o.Reviews.SetStatus(ctx, id, "cancelled", &note)
	r.emit(v.WorkspaceID, id, "cancelled")
	return r.o.Reviews.Get(ctx, id)
}
func (r *Runtime) Delete(ctx context.Context, user identity.User, id string) error {
	ctx, release, e := r.admit(ctx)
	if e != nil {
		return e
	}
	defer release()
	v, e := r.o.Reviews.Get(ctx, id)
	if e != nil {
		return e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Editor); e != nil {
		return e
	}
	note := "Cancelled by user"
	if e = r.o.Reviews.SetStatus(ctx, id, "cancelled", &note); e != nil {
		return e
	}
	r.signal(id)
	r.archiveReview(ctx, v)
	return r.o.Reviews.Delete(ctx, id)
}
