package automation

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orderedjson"
	"otto/internal/providerresolve"
	"otto/internal/review"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type GoalRoleOptions struct {
	Goals            *GoalLoopsRepo
	Manager          *sessionmanager.Manager
	Runs             *agentrun.Service
	Providers        *providerresolve.Resolver
	Workspaces       *workspaces.Repo
	Registry         *GoalRegistry
	ProviderRegistry *meta.Registry
	TempDir          string
}

// GoalRoles borrows the same manager, agent-run service and provider catalog as
// the controller. It owns only admission, cancellation and joined role work.
type GoalRoles struct {
	o      GoalRoleOptions
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
	once   sync.Once
	done   chan struct{}
}

func NewGoalRoles(ctx context.Context, o GoalRoleOptions) (*GoalRoles, error) {
	if ctx == nil || o.Goals == nil || o.Goals.store == nil || o.Manager == nil || o.Runs == nil || o.Providers == nil || o.Workspaces == nil || o.Registry == nil || o.Registry.handles == nil || o.ProviderRegistry == nil || !filepath.IsAbs(o.TempDir) {
		return nil, internal("goal roles require actual repositories, manager, shared runner, provider catalog, registry and captured temporary directory")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	life, cancel := context.WithCancel(ctx)
	return &GoalRoles{o: o, ctx: life, cancel: cancel, done: make(chan struct{})}, nil
}
func (r *GoalRoles) Close() {
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.wg.Wait()
		close(r.done)
	})
	<-r.done
}
func (r *GoalRoles) admit(ctx context.Context) (context.Context, func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return nil, nil, internal("goal role service is closed")
	}
	r.wg.Add(1)
	r.mu.Unlock()
	own, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	return own, func() { stop(); cancel(); r.wg.Done() }, nil
}
func goalRoleResult(text string) (string, bool) {
	value, e := orderedjson.Decode([]byte(text))
	if e != nil {
		return "", false
	}
	object, ok := value.(*orderedjson.Object)
	if !ok {
		return "", false
	}
	result, _ := object.Get("result")
	s, ok := result.(string)
	return s, ok
}
func validGoalRoleResult(text string) bool {
	s, ok := goalRoleResult(text)
	return ok && strings.TrimSpace(s) != ""
}
func (r *GoalRoles) stopSession(ctx context.Context, id string) {
	row, e := r.o.Manager.Get(ctx, id)
	if e != nil || row.Status == sessionmodel.Exited || row.Status == sessionmodel.Reconnectable {
		return
	}
	if r.o.ProviderRegistry.SupportsResume(row.Provider) {
		e = r.o.Manager.Suspend(ctx, id)
	} else {
		e = r.o.Manager.KillSession(ctx, id)
	}
	if e != nil {
		slog.Warn("goal role teardown failed", "session", id, "error", e)
	}
}

// Run appends a role slot after the stable executor slots. The caller passes a
// duration already bounded by the controller's remaining <=4h active budget;
// the stored source u64 limits are never narrowed in the domain/DAO.
func (r *GoalRoles) Run(ctx context.Context, loop GoalLoop, iteration, name string, role GoalLoopRoleCfg, prompt, cwd string, budget time.Duration) (string, error) {
	ctx, release, e := r.admit(ctx)
	if e != nil {
		return "", e
	}
	defer release()
	// Bind before awaits: replacement must cancel the controller this role began
	// with, not transfer its ownership to a newly installed handle.
	bound := r.o.Registry.current(loop.ID)
	ws, e := r.o.Workspaces.Get(ctx, loop.WorkspaceID)
	if e != nil {
		return "", e
	}
	user, e := identity.New(r.o.Goals.store).Get(ctx, loop.CreatedBy)
	if e != nil {
		return "", e
	}
	provider, e := r.o.Providers.Resolve(ctx, &ws, &role.Provider)
	if e != nil {
		return "", e
	}
	state := LoopAgentState{Name: name, Provider: provider, Model: role.Model, Status: "pending"}
	index, e := r.o.Goals.AppendIterAgent(ctx, iteration, state)
	if e != nil {
		return "", e
	}
	dir, e := os.MkdirTemp(r.o.TempDir, "otto-goal-role-")
	if e != nil {
		return "", internal(e.Error())
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "result.json")
	temporary := filepath.Join(dir, "result.json.tmp")
	prompt += fmt.Sprintf("\n\nExecution policy: this role is read-only except for its result file. Do not edit source, stage, commit, push, publish or send messages.\n\nFinally encode your full response as a JSON object with one string field named result. Write the complete JSON to %s, then atomically rename it to %s. A chat reply alone does not finish the turn.", temporary, output)
	metadata := orderedjson.New()
	metadata.Set("source", "goal_loop")
	metadata.Set("loop_id", loop.ID)
	metadata.Set("role", name)
	metadata.Set("model", role.Model)
	raw, e := orderedjson.Marshal(metadata)
	if e != nil {
		return "", e
	}
	raised := func() bool {
		current := r.o.Registry.current(loop.ID)
		return (bound != nil && current != bound) || (bound != nil && bound.stopped())
	}
	watch, cancel := context.WithCancel(ctx)
	if raised() {
		cancel()
	}
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		if r.o.Registry.UntilFlag(watch, raised) == nil {
			cancel()
		}
	}()
	text, turnError := review.DriveSummarizer(watch, budget, func(turnCtx context.Context, ready func(string)) (string, error) {
		out, e := r.o.Runs.RunOwnedSessionTurnWith(turnCtx, ws, user, agentrun.TurnRequest{Title: name, CWD: cwd, Provider: provider, Meta: raw, Prompt: prompt, StuckAfter: budget, OnReady: ready}, agentrun.TurnOptions{DoneFile: &output, DoneFileValidator: validGoalRoleResult})
		return out.Reply, e
	}, func(publishCtx context.Context, id string) error {
		state.SessionID = &id
		state.Status = "running"
		return r.o.Goals.SetIterAgentAt(publishCtx, iteration, index, state)
	}, r.stopSession)
	cancel()
	<-watchDone
	state.Status = "done"
	if turnError != nil {
		state.Status = "error"
		state.Note = turnError.Error()
	}
	if e = r.o.Goals.SetIterAgentAt(context.WithoutCancel(ctx), iteration, index, state); e != nil {
		return "", e
	}
	if turnError != nil {
		return "", core.Error{Kind: core.Upstream, Detail: turnError.Error()}
	}
	result, ok := goalRoleResult(text)
	if !ok {
		return "", core.Error{Kind: core.Upstream, Detail: "missing role result"}
	}
	return result, nil
}

// Define is the actual managed definition turn before a loop exists. It has
// the source five-minute budget and owns its scratch through joined cleanup.
func (r *GoalRoles) Define(ctx context.Context, ws workspaces.Workspace, user identity.User, role GoalLoopRoleCfg, prompt, cwd string) (string, error) {
	ctx, release, e := r.admit(ctx)
	if e != nil {
		return "", e
	}
	defer release()
	dir, e := os.MkdirTemp(r.o.TempDir, "otto-goal-define-")
	if e != nil {
		return "", internal(e.Error())
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "result.json")
	prompt += fmt.Sprintf("\nDo not change source, commit, push, or publish. Encode your full response in a JSON object with one string field result. Write the complete JSON to %s, then atomically rename it to %s.", filepath.Join(dir, "result.tmp"), output)
	provider, e := r.o.Providers.Resolve(ctx, &ws, &role.Provider)
	if e != nil {
		return "", e
	}
	metadata := orderedjson.New()
	metadata.Set("source", "goal_loop")
	metadata.Set("role", "definer")
	metadata.Set("model", role.Model)
	raw, e := orderedjson.Marshal(metadata)
	if e != nil {
		return "", e
	}
	const budget = 300 * time.Second
	text, e := review.DriveSummarizer(ctx, budget, func(turnCtx context.Context, ready func(string)) (string, error) {
		out, e := r.o.Runs.RunOwnedSessionTurnWith(turnCtx, ws, user, agentrun.TurnRequest{Title: "Goal definer", CWD: cwd, Provider: provider, Meta: raw, Prompt: prompt, StuckAfter: budget, OnReady: ready}, agentrun.TurnOptions{DoneFile: &output, DoneFileValidator: validGoalRoleResult})
		return out.Reply, e
	}, func(context.Context, string) error { return nil }, r.stopSession)
	if e != nil {
		return "", core.Error{Kind: core.Upstream, Detail: e.Error()}
	}
	result, ok := goalRoleResult(text)
	if !ok {
		return "", core.Error{Kind: core.Upstream, Detail: "missing definition result"}
	}
	return result, nil
}
