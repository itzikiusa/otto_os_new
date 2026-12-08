package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/channelsrepo"
	"otto/internal/chronotime"
	"otto/internal/product"
	"otto/internal/providerresolve"
	"otto/internal/review"
	"otto/internal/runcancel"
	"otto/internal/secrets"
	"otto/internal/swarmrepo"
	"otto/internal/transcript"
	"otto/internal/usage"
	"otto/internal/workspaces"
)

// Host binds the actual daemon services. It does not activate coordinators or
// schedulers. All borrowed services stay alive through runtime work and Close;
// only this host's wake listener is owned here, never the shared Manager/Turns.
type Host struct {
	options      HostOptions
	gitHost      SwarmGitHost
	coordinates  coordinatorState
	utilization  utilizationState
	ctx          context.Context
	cancel       context.CancelFunc
	wake         *WakeRegistry
	runCancels   *runcancel.Registry
	roles        *access.RoleChecker
	workspaces   *workspaces.Repo
	integrations *channelsrepo.IntegrationsRepo
	resolver     *providerresolve.Resolver
	seeder       *product.TaskSeeder
	roots        transcript.RootsEnv
	close        sync.Once
	admission    sync.Mutex
	closed       bool
	operations   sync.WaitGroup
	done         chan struct{}
}

func NewHost(parent context.Context, o HostOptions) (*Host, error) {
	if parent == nil {
		return nil, errors.New("swarm host requires parent context")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	if o.Store == nil || o.Repository == nil || !o.Repository.UsesStore(o.Store) || o.Service == nil || !o.Service.DependenciesMatch(o.Store, o.Control) || o.Manager == nil || !o.Manager.DependenciesMatch(o.Store, o.Events) || !o.Manager.UsesProviders(o.Providers) || !o.Manager.UsesHome(o.Home) || o.Turns == nil || !o.Turns.UsesManager(o.Manager) || o.Events == nil || o.Providers == nil || nilSecretStore(o.Secrets) || !o.Transports.Ready() || o.Orchestrator == nil || o.Library == nil || !o.Contexts.UsesLibrary(o.Library) || !filepath.IsAbs(o.Library.Root) || o.Products == nil || !o.Products.UsesStore(o.Store) || o.Usage == nil || o.Budgets == nil || !o.Budgets.UsesStore(o.Store) || o.LookupEnv == nil || !filepath.IsAbs(o.DataDir) || !filepath.IsAbs(o.Home) || !filepath.IsAbs(o.TempDir) {
		return nil, errors.New("swarm host requires actual same-state service/control/manager/turns/registry/bus/products/budgets and captured library/secrets/orchestrator/usage/home/data/temp/environment")
	}
	resolver, e := providerresolve.New(o.Store, o.Providers)
	if e != nil {
		return nil, e
	}
	seeder, e := product.NewTaskSeeder(product.TaskSeederOptions{PlannerPaths: o.PlannerPaths, Store: o.Store, Repository: o.Products, Swarms: o.Repository, Orchestrator: o.Orchestrator, Events: o.Events, Home: o.Home, TempDir: o.TempDir})
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	wake, e := NewWakeRegistry(ctx, o.Events)
	if e != nil {
		cancel()
		return nil, e
	}
	e2e, _ := o.LookupEnv("OTTO_E2E")
	explicit, _ := o.LookupEnv(transcript.RootsEnvironment)
	var codex *string
	if v, ok := o.LookupEnv("CODEX_HOME"); ok && v != "" {
		codex = &v
	}
	roots := transcript.RootsEnv{Explicit: explicit, Isolated: strings.TrimSpace(e2e) == "1" || strings.EqualFold(strings.TrimSpace(e2e), "true"), CodexHome: codex}
	return &Host{options: o, gitHost: o.resolveGitHost(), ctx: ctx, cancel: cancel, wake: wake, runCancels: runcancel.New(), roles: access.NewRoleChecker(o.Store), workspaces: workspaces.New(o.Store), integrations: channelsrepo.NewIntegrationsRepo(o.Store), resolver: resolver, seeder: seeder, roots: roots, done: make(chan struct{})}, nil
}
func nilSecretStore(s secrets.SecretStore) bool {
	if s == nil {
		return true
	}
	v := reflect.ValueOf(s)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Func, reflect.Chan, reflect.Slice:
		return v.IsNil()
	}
	return false
}
func (h *Host) Close() { _ = h.CloseContext(context.Background()) }
func (h *Host) CloseContext(ctx context.Context) error {
	h.close.Do(func() {
		h.admission.Lock()
		h.closed = true
		h.cancel()
		h.admission.Unlock()
		go func() { h.wake.Close(); h.operations.Wait(); close(h.done) }()
	})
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

// admitOperation tracks the entire synchronous native/provider operation and
// its request-cancellation callback. A timed-out Close can be observed again;
// it never claims that a still-held cleanup has joined.
func (h *Host) admitOperation(request context.Context) (context.Context, func(), error) {
	h.admission.Lock()
	defer h.admission.Unlock()
	if h.closed || h.ctx.Err() != nil {
		return nil, nil, errors.New("swarm runtime is closed")
	}
	if e := request.Err(); e != nil {
		return nil, nil, e
	}
	ctx, cancel := context.WithCancel(h.ctx)
	callbackDone := make(chan struct{})
	stop := context.AfterFunc(request, func() { defer close(callbackDone); cancel() })
	h.operations.Add(1)
	var once sync.Once
	release := func() {
		once.Do(func() {
			if !stop() {
				<-callbackDone
			}
			cancel()
			h.operations.Done()
		})
	}
	return ctx, release, nil
}
func (h *Host) AvailableProviders() []string {
	out := []string{}
	for _, name := range h.options.Providers.Names() {
		if name != "shell" {
			out = append(out, name)
		}
	}
	return out
}
func (h *Host) ResolveProviderOrFallback(ctx context.Context, workspace *workspaces.Workspace, requested *string, site string) string {
	return h.resolver.ResolveOrFallback(ctx, workspace, requested, site)
}
func (h *Host) BudgetBlocked(ctx context.Context, workspace string) (bool, *string) {
	v := h.options.Budgets.CheckBudget(ctx, workspace, "")
	return v.Blocked, v.Reason
}
func (h *Host) SessionUsageTotals(ctx context.Context, id string, since *chronotime.Time) *usage.SessionTotals {
	return h.options.Usage.SessionTotalsForBackground(ctx, id, since)
}
func (h *Host) SeedTasks(ctx context.Context, project swarmrepo.SwarmProject, user, goal string) {
	h.seeder.SeedTasks(ctx, project, user, goal)
}
func (h *Host) sessionJSONLPath(cwd, id string) string {
	// Source review/orchestrator helpers resolve local roots without DataDir or
	// account metadata, then fall back to the primary HOME project directory.
	roots := h.roots.ForSession(nil, h.options.Home, nil, nil)
	if path := roots.ClaudeSessionFile(cwd, id); path != nil {
		return *path
	}
	return transcript.JoinPath(transcript.DefaultClaudeRoot(h.options.Home), transcript.EncodeCWD(cwd), id+".jsonl")
}
func (h *Host) TranscriptLen(cwd, id string) uint64 {
	info, e := os.Stat(h.sessionJSONLPath(cwd, id))
	if e != nil {
		return 0
	}
	return uint64(info.Size())
}
func (h *Host) ClaudeTurnTail(path string, offset uint64) *transcript.ClaudeTail {
	return transcript.ClaudeTailFromOffset(path, offset)
}

type PtyTimings struct{ PromptLandWait, WaitingIdle time.Duration }

func (h *Host) PtyTimings() PtyTimings {
	return PtyTimings{time.Duration(review.PromptLandWaitSeconds) * time.Second, time.Duration(review.WaitingIdleSeconds) * time.Second}
}
func (h *Host) ClaudePromptLanded(ctx context.Context, id, cwd string, offset uint64, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		if ctx.Err() != nil || h.ctx.Err() != nil {
			return false
		}
		if row, e := h.options.Manager.Get(ctx, id); e == nil && row.ProviderSessionID != nil {
			if review.UserRecordAfter(h.sessionJSONLPath(cwd, *row.ProviderSessionID), offset) {
				return true
			}
		}
		if !time.Now().Before(deadline) {
			return false
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-h.ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}
