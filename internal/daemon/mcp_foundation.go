package daemon

// Host-lifetime adaptation of frozen1f boot/recovery.rs, transport.rs and
// feature_guard.rs. Root owns application activation and supplies this exact
// bridge to the authenticated event socket. No helper here starts a session.
import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"

	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/mcp/uibridge"
	"otto/internal/mcphttp"
	"otto/internal/mcprepo"
	"otto/internal/repodirectory"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmcp"
	"otto/internal/state"
)

type mcpFoundationOptions struct {
	Store  *state.Store
	Events *events.Bus
	BootID string
}

type mcpFoundation struct {
	store     *state.Store
	bridge    *uibridge.Bridge
	agents    *agentpolicy.Service
	mu        sync.Mutex
	closed    bool
	restore   *uibridge.BootRestore
	revoke    func()
	closeOnce sync.Once
}

func newMCPFoundation(ctx context.Context, options mcpFoundationOptions) (*mcpFoundation, error) {
	if ctx == nil || options.Store == nil || options.Store.Reader == nil || options.Store.Writer == nil || options.Events == nil || options.BootID == "" {
		return nil, errors.New("MCP foundation requires actual state, event bus and process boot identity")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := &mcpFoundation{store: options.Store}
	var err error
	f.bridge, err = uibridge.New(uibridge.Options{BootID: options.BootID, BootRestore: f.bootRestore})
	if err != nil {
		return nil, err
	}
	f.agents, err = agentpolicy.New(agentpolicy.Options{Store: options.Store, Events: options.Events, BootID: options.BootID})
	if err != nil {
		return nil, err
	}
	// Scoped ownership preserves the original FIRST_WINS behavior for unscoped
	// stores, without capturing the first private application's subsequently closed bus.
	bus := options.Events
	f.revoke, err = mcprepo.RegisterApprovalChangeScope(options.Store, func(change mcp.ApprovalChange) {
		_, _ = bus.Publish(events.McpApprovalChanged{ApprovalID: change.ApprovalID, WorkspaceID: change.WorkspaceID, Status: change.Status})
	})
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (f *mcpFoundation) bootRestore() *uibridge.BootRestore {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.restore == nil {
		return nil
	}
	copy := *f.restore
	return &copy
}

// Only a successful real RestoreAll publishes metadata. The first successful
// checkpoint wins, matching source OnceLock, and callers receive owned copies.
func (f *mcpFoundation) restoreSessions(ctx context.Context, manager *sessionmanager.Manager) (sessionmanager.RestoreSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || ctx == nil || manager == nil {
		return sessionmanager.RestoreSummary{}, errors.New("MCP recovery requires an open foundation and actual manager/context")
	}
	if err := ctx.Err(); err != nil {
		return sessionmanager.RestoreSummary{}, err
	}
	summary, err := manager.RestoreAll(ctx)
	if err != nil {
		return summary, err
	}
	if f.restore == nil {
		f.restore = &uibridge.BootRestore{KeptRunning: uint64(summary.KeptRunning), Suspended: uint64(summary.Suspended)}
	}
	return summary, nil
}

// template is the independently matched host route, never a page-selected path.
// HTTP feature_guard uses ManagedSessionID before MCPSessionID; this differs
// intentionally from the separate outward agent-policy binding precedence.
func (f *mcpFoundation) managedWrite(r *http.Request, caller auth.Context, template string) error {
	if r == nil {
		return errors.New("MCP route policy requires an actual request")
	}
	if agentpolicy.ReadOnlyRouteAllowed(r.Method, template) {
		return nil
	}
	sid := caller.ManagedSessionID
	if sid == nil {
		sid = caller.MCPSessionID
	}
	if sid == nil {
		return nil
	}
	readOnly := f.agents.SessionReadOnly(r.Context(), *sid)
	if readOnly == nil || *readOnly {
		return forbidden("this agent session is read-only: it may read but not change anything")
	}
	return nil
}

type mcpFoundationHostOptions struct {
	Manager                *sessionmanager.Manager
	Artifacts              *designhall.Store
	LegacyLaunchers        *sessionmcp.Launchers
	Home, BaseURL, Version string
	Environment            []string
	Guard                  mcphttp.RequestGuard
}

func (f *mcpFoundation) hostOptions(options mcpFoundationHostOptions) (mcpHostOptions, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || options.Manager == nil || options.Artifacts == nil || options.LegacyLaunchers == nil || !filepath.IsAbs(options.Home) || options.Environment == nil || options.Version == "" || options.Guard == nil {
		return mcpHostOptions{}, errors.New("MCP host binding requires actual manager/design store, captured HOME/environment/version and independent route guard")
	}
	if err := validateMCPOrigin(options.BaseURL); err != nil {
		return mcpHostOptions{}, err
	}
	environment := append([]string{}, options.Environment...)
	repositories, err := repodirectory.New(repodirectory.Options{Store: f.store, Sessions: options.Manager, Source: newDaemonRepoDirectorySource(context.Background(), f.store, environment), LookupEnv: capturedMCPLookup(environment, options.Home)})
	if err != nil {
		return mcpHostOptions{}, err
	}
	return mcpHostOptions{Home: options.Home, BaseURL: options.BaseURL, Version: options.Version, Environment: environment, UIBridge: f.bridge, AgentPolicy: f.agents, Repositories: repositories, Artifacts: options.Artifacts, LegacyLaunchers: options.LegacyLaunchers, Guard: options.Guard}, nil
}

// Close fences new scoped approval dispatch and joins callbacks before the
// caller closes its borrowed bus/store. It never closes shared dependencies.
func (f *mcpFoundation) Close() {
	f.closeOnce.Do(func() {
		f.mu.Lock()
		f.closed = true
		revoke := f.revoke
		f.revoke = nil
		f.mu.Unlock()
		if revoke != nil {
			revoke()
		}
	})
}
