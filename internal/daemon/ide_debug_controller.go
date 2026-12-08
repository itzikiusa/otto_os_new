package daemon

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/filesystemhttp"
	"otto/internal/idedap"
	"otto/internal/spa"
	"otto/internal/state"
)

type localDebugStart struct {
	Root, Program, CWD, ConfigID, SDKPath string
	Args                                  []string
	Env                                   map[string]string
	Breakpoints                           []localDebugBreakpoint
}

type localDebugBreakpoint struct {
	Path         string  `json:"path"`
	Line         uint32  `json:"line"`
	Enabled      *bool   `json:"enabled,omitempty"`
	Condition    *string `json:"condition,omitempty"`
	HitCondition *string `json:"hit_condition,omitempty"`
	LogMessage   *string `json:"log_message,omitempty"`
	Verified     *bool   `json:"verified,omitempty"`
	Message      *string `json:"message,omitempty"`
}

type localDebugSnapshot struct {
	ID                  string                 `json:"id"`
	Revision            uint64                 `json:"revision"`
	Title               string                 `json:"title"`
	Language            string                 `json:"language"`
	Adapter             string                 `json:"adapter"`
	State               string                 `json:"state"`
	TargetRoot          string                 `json:"target_root"`
	ConfigID            string                 `json:"config_id,omitempty"`
	Breakpoints         []localDebugBreakpoint `json:"breakpoints"`
	Inline              []struct{}             `json:"inline_values"`
	Output              []localDebugOutput     `json:"output"`
	OutputSeq           uint64                 `json:"output_seq"`
	StateVersion        uint64                 `json:"state_version"`
	Error               *string                `json:"error"`
	SupportsSetVariable bool                   `json:"supports_set_variable"`
	SupportsHotSwap     bool                   `json:"supports_hot_swap"`
	SupportsReadMemory  bool                   `json:"supports_read_memory"`
	SupportsDisassemble bool                   `json:"supports_disassemble"`
	idedap.Stop
}

type localDebugOutput struct {
	Category string `json:"category"`
	Text     string `json:"text"`
	Seq      uint64 `json:"seq"`
}

type localDebugController struct {
	life        context.Context
	authority   filesystemhttp.IDELocalDebugAuthority
	store       *state.Store
	prepare     func(context.Context, context.Context, auth.Context, localDelvePlan) (*localDelveLaunch, error)
	delve       string
	goSDK       *localDelveGoSDK
	environment []string
	mu          sync.Mutex
	closed      bool
	active      *localDebugSession
}

func newLocalDebugController(life context.Context, authority filesystemhttp.IDELocalDebugAuthority, packages *spa.FirstPartyPluginUI, tempDir, delve string, environment []string) *localDebugController {
	return &localDebugController{life: life, authority: authority, delve: delve, goSDK: selectLocalDelveGoSDK(tempDir, environment), environment: slices.Clone(environment),
		prepare: func(request, lifetime context.Context, actor auth.Context, plan localDelvePlan) (*localDelveLaunch, error) {
			return prepareLocalDelveWorker(request, lifetime, actor, packages, tempDir, plan)
		}}
}

func authorizeLocalDebugActor(ctx context.Context, actor auth.Context) (context.Context, error) {
	cred := auth.RequestCredentialFrom(ctx)
	if actor.ManagedSessionID != nil || actor.MCPSessionID != nil || actor.MCPOnly || actor.Scope != nil || actor.MCPInternal {
		cred.RootWithheld = true
	}
	ctx = auth.WithRequestCredential(ctx, cred)
	if !auth.RootAuthority(ctx, actor.EffectiveUser) || actor.EffectiveUser.ID == "" {
		return ctx, auth.RootRefusal(ctx)
	}
	return ctx, nil
}

func (c *localDebugController) Start(request context.Context, actor auth.Context, in localDebugStart) (localDebugSnapshot, error) {
	request, err := authorizeLocalDebugActor(request, actor)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	if c.authority == nil || !filepath.IsAbs(c.delve) || filepath.Base(c.delve) != "dlv" || c.environment == nil {
		return localDebugSnapshot{}, core.Error{Kind: core.Upstream, Detail: "local Delve runtime is unavailable"}
	}
	if len(in.Breakpoints) > 256 {
		return localDebugSnapshot{}, core.Error{Kind: core.Invalid, Detail: "too many initial debug breakpoints"}
	}
	paths := make([]string, len(in.Breakpoints))
	for i, bp := range in.Breakpoints {
		if bp.Line == 0 {
			return localDebugSnapshot{}, core.Error{Kind: core.Invalid, Detail: "debug breakpoint requires a positive line"}
		}
		paths[i] = bp.Path
	}
	grant, err := c.authority.AuthorizeLocalDebug(request, actor.EffectiveUser, in.Root, in.Program, in.CWD, paths)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	if in.ConfigID != "" {
		if err := c.validateSavedDelveConfiguration(request, actor, in, grant); err != nil {
			return localDebugSnapshot{}, err
		}
	}
	goBuild, err := c.planLocalDelveGoBuild(grant, in.SDKPath)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	plan := idedap.DelveLaunchPlan{Root: grant.Root, Program: grant.Program, CWD: grant.CWD,
		Args: slices.Clone(in.Args), Env: make(map[string]string)}
	for k, v := range in.Env {
		plan.Env[k] = v
	}
	bps := make([]localDebugBreakpoint, len(in.Breakpoints))
	for i, bp := range in.Breakpoints {
		bp.Path = grant.BreakpointPaths[i]
		enabled := bp.Enabled == nil || *bp.Enabled
		bps[i] = localDebugBreakpoint{
			Path: bp.Path, Line: bp.Line, Enabled: &enabled,
			Condition: cloneDebugText(bp.Condition), HitCondition: cloneDebugText(bp.HitCondition), LogMessage: cloneDebugText(bp.LogMessage),
		}
		if enabled {
			plan.Breakpoints = append(plan.Breakpoints, idedap.DelveBreakpoint{
				Path: bp.Path, Line: bp.Line, Condition: debugText(bp.Condition), HitCondition: debugText(bp.HitCondition), LogMessage: debugText(bp.LogMessage),
			})
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := request.Err(); err != nil {
		return localDebugSnapshot{}, err
	}
	if c.closed || c.life.Err() != nil || c.active != nil && !c.active.reaped() {
		return localDebugSnapshot{}, core.Error{Kind: core.Conflict, Detail: "local Delve already active or shutting down"}
	}
	life, cancel := context.WithCancel(context.WithoutCancel(c.life))
	snap := localDebugSnapshot{ID: core.NewID(), Revision: 1, StateVersion: 1,
		Title: "Go · " + filepath.Base(grant.Program), Language: "go", Adapter: "dlv", State: "starting",
		TargetRoot: grant.Root, ConfigID: in.ConfigID, Breakpoints: bps, Inline: []struct{}{}, Output: []localDebugOutput{}, Stop: emptyDebugStop(0)}
	s := &localDebugSession{id: snap.ID, owner: actor.EffectiveUser.ID, life: life, cancel: cancel, snapshot: snap,
		changed: make(chan struct{}), done: make(chan struct{}), stopping: make(chan struct{})}
	c.active = s
	credential := auth.CarryRequestCredential(request, life)
	go s.run(c.life, plan, grant.Recheck, func() (*localDelveLaunch, error) {
		return c.prepare(credential, life, actor, localDelvePlan{
			targetKind: "local", adapterName: "dlv", executable: c.delve, cwd: grant.CWD,
			adapterArgs: []string{"dap", "--listen=127.0.0.1:0"}, environment: c.environment, goBuild: goBuild,
		})
	})
	return snap, nil
}

func cloneDebugText(v *string) *string {
	if v == nil {
		return nil
	}
	s := *v
	return &s
}

func debugText(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func (c *localDebugController) find(ctx context.Context, actor auth.Context, id string) (*localDebugSession, error) {
	if _, err := authorizeLocalDebugActor(ctx, actor); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil || c.active.id != id || c.active.owner != actor.EffectiveUser.ID {
		return nil, core.Error{Kind: core.NotFound, Detail: "local debug session not found"}
	}
	return c.active, nil
}

func (c *localDebugController) Snapshot(actor auth.Context, id string) (localDebugSnapshot, error) {
	s, err := c.find(context.Background(), actor, id)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot, nil
}

func (c *localDebugController) NextSnapshot(wait context.Context, actor auth.Context, id string, after uint64) (localDebugSnapshot, error) {
	s, err := c.find(wait, actor, id)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	for {
		if err := wait.Err(); err != nil {
			return localDebugSnapshot{}, err
		}
		s.mu.Lock()
		snap, changed := s.snapshot, s.changed
		s.mu.Unlock()
		if snap.Revision > after {
			return snap, nil
		}
		if debugTerminal(snap.State) {
			return localDebugSnapshot{}, io.EOF
		}
		select {
		case <-wait.Done():
			return localDebugSnapshot{}, wait.Err()
		case <-changed:
		}
	}
}

func (c *localDebugController) Stop(wait context.Context, actor auth.Context, id string) (localDebugSnapshot, error) {
	s, err := c.find(wait, actor, id)
	if err != nil {
		return localDebugSnapshot{}, err
	}
	s.requestStop(nil)
	return s.waitDone(wait)
}

func (c *localDebugController) Close(wait context.Context) error {
	c.mu.Lock()
	c.closed = true
	s := c.active
	c.mu.Unlock()
	if s == nil {
		return nil
	}
	s.requestStop(nil)
	if _, err := s.waitDone(wait); err != nil && wait.Err() != nil {
		return err
	}
	s.mu.Lock()
	lease, cleanup, uncertain := s.lease, s.cleanup, s.debuggeeUnproved
	s.mu.Unlock()
	if cleanup != nil && lease != nil {
		cleanup = lease.Close(wait)
		s.mu.Lock()
		s.cleanup = cleanup
		s.mu.Unlock()
	}
	return errors.Join(cleanup, uncertain)
}

func (c *localDebugController) Variables(wait context.Context, actor auth.Context, id string, reference int64) ([]idedap.Variable, error) {
	s, err := c.find(wait, actor, id)
	if err != nil {
		return nil, err
	}
	return s.variables(wait, reference)
}

func debugTerminal(state string) bool { return state == "error" || state == "terminated" }

func normalizeDebugOutput(category, text string) (string, string) {
	if category != "stdout" && category != "stderr" {
		category = "console"
	}
	if len(text) > 8192 {
		text = strings.ToValidUTF8(text[:8192], "\uFFFD")
	}
	return category, text
}
