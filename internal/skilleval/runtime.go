package skilleval

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/notifications"
	"otto/internal/orderedjson"
	"otto/internal/runcancel"
	"otto/internal/settings"
	"otto/internal/skillevalcore"
	"otto/internal/skillevalscore"
	"otto/internal/skillmodel"
	"otto/internal/state"
	"strings"
	"sync"
	"time"
)

type evalAttempt struct {
	guard *runcancel.Guard
	done  chan struct{}
}
type Runtime struct {
	o                  RuntimeOptions
	gitHost            EvalGitHost
	ctx                context.Context
	cancel             context.CancelFunc
	registry           *runcancel.Registry
	notices            *notifications.Service
	mu                 sync.Mutex
	closed             bool
	tasks              sync.WaitGroup
	done               chan struct{}
	attempts           map[string]map[*evalAttempt]bool
	beforeRun          func()
	afterRatingPending func(context.Context, string) error
	beforeRetryDiff    func(context.Context, string) error
}

func NewRuntime(parent context.Context, o RuntimeOptions) (*Runtime, error) {
	gitHost := o.resolveGitHost()
	if parent == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Evals == nil || !o.Evals.UsesStore(o.Store) || o.Golden == nil || !o.Golden.UsesStore(o.Store) || o.Matrices == nil || !o.Matrices.UsesStore(o.Store) || o.Workspaces == nil || !o.Workspaces.UsesStore(o.Store) || o.Roles == nil || !o.Roles.UsesStore(o.Store) || o.Manager == nil || !o.Manager.DependenciesMatch(o.Store, o.Events) || !o.Manager.UsesProviders(o.Registry) || !o.Manager.UsesHome(o.Home) || o.Turns == nil || !o.Turns.UsesManager(o.Manager) || o.Orchestrator == nil || o.Registry == nil || o.Resolver == nil || !o.Resolver.DependenciesMatch(o.Store, o.Registry) || o.Library == nil || o.Trust == nil || !o.Trust.UsesHome(o.Home) || gitHost == nil || !gitHost.UsesStore(o.Store) || o.Scoring == nil || !o.Scoring.UsesStore(o.Store) || !o.Scoring.UsesEvents(o.Events) || o.Proof == nil || !o.Proof.UsesStore(o.Store) || !o.Proof.UsesEvents(o.Events) || o.Home == "" || (o.TempRoots == nil && o.TempDir == "") {
		return nil, core.Error{Kind: core.Invalid, Detail: "skill eval runtime requires actual shared state, repositories, manager, turns, orchestrator, providers, library, trust, scoring, Proof, events and captured roots"}
	}
	if o.TempRoots != nil {
		roots := *o.TempRoots
		o.TempRoots = &roots
	}
	repo, e := notifications.New(o.Store)
	if e != nil {
		return nil, e
	}
	notices, e := notifications.NewService(repo, o.Events)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &Runtime{o: o, gitHost: gitHost, ctx: ctx, cancel: cancel, registry: runcancel.New(), notices: notices, attempts: map[string]map[*evalAttempt]bool{}}, nil
}
func (r *Runtime) UsesStore(s *state.Store) bool { return r != nil && s != nil && r.o.Store == s }
func (r *Runtime) UsesEvents(b *events.Bus) bool { return r != nil && b != nil && r.o.Events == b }
func (r *Runtime) admit(parent context.Context) (context.Context, func(), error) {
	if e := parent.Err(); e != nil {
		return nil, nil, e
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return nil, nil, errors.New("skill eval runtime closed")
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
func (r *Runtime) register(id string, guard *runcancel.Guard) *evalAttempt {
	a := &evalAttempt{guard: guard, done: make(chan struct{})}
	r.mu.Lock()
	if r.attempts[id] == nil {
		r.attempts[id] = map[*evalAttempt]bool{}
	}
	r.attempts[id][a] = true
	r.tasks.Add(1)
	r.mu.Unlock()
	return a
}
func (r *Runtime) retire(id string, a *evalAttempt) {
	a.guard.Release()
	r.mu.Lock()
	delete(r.attempts[id], a)
	if len(r.attempts[id]) == 0 {
		delete(r.attempts, id)
	}
	close(a.done)
	r.mu.Unlock()
	r.tasks.Done()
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
func (r *Runtime) sources() SourceResolver {
	return SourceResolver{Library: r.o.Library, Home: r.o.Home, TempDir: r.standardTempDir()}
}
func (r *Runtime) worktrees() Worktrees {
	return Worktrees{Home: r.o.Home, TempDir: r.standardTempDir(), ScratchDir: r.o.ScratchDir}
}
func (r *Runtime) emit(ws, id string, status skillmodel.SkillEvalStatus) {
	_, _ = r.o.Events.Publish(events.SkillEvalUpdated{WorkspaceID: ws, RunID: id, Status: string(status)})
}
func (r *Runtime) loadConfig(ctx context.Context) skillmodel.SkillEvalConfig {
	provider := r.o.Resolver.ResolveOrFallback(ctx, nil, nil, "skill_eval.config")
	raw, e := settings.New(r.o.Store).Get(ctx, "skill_eval")
	if e == nil && raw != nil {
		if v, e := orderedjson.Decode(raw); e == nil {
			if cfg, e := skillmodel.FromValue[skillmodel.SkillEvalConfig](v); e == nil {
				return cfg
			}
		}
	}
	return skillevalcore.DefaultSkillEvalConfig(provider)
}
func (r *Runtime) SetConfig(ctx context.Context, cfg skillmodel.SkillEvalConfig) error {
	ctx, release, e := r.admit(ctx)
	if e != nil {
		return e
	}
	defer release()
	raw, e := skillmodel.Marshal(cfg)
	if e != nil {
		return e
	}
	return settings.New(r.o.Store).Put(ctx, "skill_eval", raw)
}
func (r *Runtime) Start(parent context.Context, user identity.User, ws string, q skillmodel.StartSkillEvalReq) (skillmodel.SkillEval, error) {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return skillmodel.SkillEval{}, e
	}
	defer release()
	if e = r.o.Roles.Check(ctx, user, ws, auth.Editor); e != nil {
		return skillmodel.SkillEval{}, e
	}
	return r.launch(ctx, user, ws, q, nil, nil)
}
func (r *Runtime) launch(ctx context.Context, user identity.User, workspace string, q skillmodel.StartSkillEvalReq, matrix *string, dims *[3]string) (skillmodel.SkillEval, error) {
	name, task, e := validateRequest(ctx, r.sources(), r.o.Golden, workspace, &q)
	if e != nil {
		return skillmodel.SkillEval{}, e
	}
	ws, e := r.o.Workspaces.Get(ctx, workspace)
	if e != nil {
		return skillmodel.SkillEval{}, e
	}
	config, e := skillmodel.ToValue(q)
	if e != nil {
		config = nil
	}
	v, e := r.o.Evals.CreateEvalEx(ctx, workspace, name, task, strings.TrimSpace(q.ImplCLI), q.Iterations, config, q.Mode, q.GoldenTaskID, matrix, dims)
	if e != nil {
		return v, e
	}
	a := r.register(v.ID, r.registry.Register(v.ID))
	go func() {
		defer r.retire(v.ID, a)
		defer func() { _ = recover() }()
		if r.beforeRun != nil {
			r.beforeRun()
		}
		e := r.runEval(r.ctx, a.guard.Flag(), v.ID, ws, user, q)
		a.guard.Release()
		status := skillmodel.EvalDone
		var detail *string
		if a.guard.IsCancelled() || r.ctx.Err() != nil {
			status = skillmodel.EvalCancelled
			s := "Cancelled by user"
			detail = &s
		} else if e != nil {
			status = skillmodel.EvalError
			s := e.Error()
			detail = &s
		}
		settle := context.WithoutCancel(r.ctx)
		changed, e := r.o.Evals.FinishRunning(settle, v.ID, status, detail)
		if e == nil && changed {
			r.notify(settle, v.ID, q.Source.Reference, status)
			r.emit(ws.ID, v.ID, status)
		}
	}()
	return v, nil
}
func (r *Runtime) notify(ctx context.Context, id, skill string, status skillmodel.SkillEvalStatus) {
	severity := events.NoticeSeverity("error")
	body := "Skill '" + skill + "' evaluation failed"
	if status == skillmodel.EvalCancelled {
		severity = "warn"
		body = "Skill '" + skill + "' evaluation cancelled"
	} else if status == skillmodel.EvalDone {
		severity = "info"
		detail := "finished"
		if v, e := r.o.Evals.GetEval(ctx, id); e == nil && v.BestScore != nil {
			index := uint32(0)
			if v.BestIteration != nil {
				index = *v.BestIteration
			}
			detail = fmt.Sprintf("best score %.0f (iteration %d)", *v.BestScore, index)
		}
		body = "Skill '" + skill + "' — " + detail
	}
	key := "skilleval:" + id
	_, _ = r.notices.Create(ctx, notifications.NewNotice{Kind: "system", Severity: severity, Title: "Skill evaluation finished", Body: body, SourceKey: &key})
}
func (r *Runtime) Get(parent context.Context, user identity.User, id string) (skillmodel.SkillEval, error) {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return skillmodel.SkillEval{}, e
	}
	defer release()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e == nil {
		e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Viewer)
	}
	return v, e
}
func (r *Runtime) List(parent context.Context, user identity.User, ws string) ([]skillmodel.SkillEval, error) {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return nil, e
	}
	defer release()
	if e = r.o.Roles.Check(ctx, user, ws, auth.Viewer); e != nil {
		return nil, e
	}
	return r.o.Evals.ListForWorkspace(ctx, ws)
}
func (r *Runtime) archive(ctx context.Context, v skillmodel.SkillEval) {
	for _, it := range v.Iterations {
		if it.ImplSessionID != nil {
			_, _ = r.o.Manager.Archive(ctx, *it.ImplSessionID)
		}
		for _, a := range it.Agents {
			if a.SessionID != nil {
				_, _ = r.o.Manager.Archive(ctx, *a.SessionID)
			}
		}
	}
}
func (r *Runtime) hasLive(id string) bool {
	return r.registry.IsLive(id) || r.registry.IsLivePrefix(id+":retry:")
}
func (r *Runtime) cancelRun(ctx context.Context, id string) error {
	release, e := skillevalscore.UpdateGuard(ctx, id)
	if e != nil {
		return e
	}
	defer release()
	changed, e := r.o.Evals.CancelRunning(ctx, id, "Cancelled by user")
	if e != nil {
		return e
	}
	if !changed {
		if !r.hasLive(id) {
			return nil
		}
		note := "Cancelled by user"
		if e = r.o.Evals.SetStatus(ctx, id, skillmodel.EvalCancelled, &note); e != nil {
			return e
		}
	}
	r.registry.Signal(id)
	r.registry.SignalPrefix(id + ":retry:")
	if v, e := r.o.Evals.GetEval(ctx, id); e == nil {
		r.archive(ctx, v)
	}
	return nil
}
func (r *Runtime) Cancel(parent context.Context, user identity.User, id string) (skillmodel.SkillEval, error) {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return skillmodel.SkillEval{}, e
	}
	defer release()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return v, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Editor); e != nil {
		return v, e
	}
	if e = r.cancelRun(ctx, id); e != nil {
		return v, e
	}
	return r.o.Evals.GetEval(ctx, id)
}
func (r *Runtime) Delete(parent context.Context, user identity.User, id string) error {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return e
	}
	defer release()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Editor); e != nil {
		return e
	}
	if e = r.cancelRun(ctx, id); e != nil {
		return e
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for r.hasLive(id) {
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-deadline.C:
			timer.Stop()
			return core.Error{Kind: core.Conflict, Detail: "evaluation is still stopping; retry deletion shortly"}
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	if ws, e := r.o.Workspaces.Get(ctx, v.WorkspaceID); e == nil {
		r.worktrees().Cleanup(ctx, ws.RootPath, v)
	}
	return r.o.Evals.Delete(ctx, id)
}

func (r *Runtime) Config(parent context.Context) (skillmodel.SkillEvalConfig, error) {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return skillmodel.SkillEvalConfig{}, e
	}
	defer release()
	return r.loadConfig(ctx), nil
}
func (r *Runtime) CancelRun(parent context.Context, id string) error {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return e
	}
	defer release()
	return r.cancelRun(ctx, id)
}
