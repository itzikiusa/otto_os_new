package contextengine

import (
	"context"
	"path/filepath"
	"strings"

	"otto/internal/workspacehttp"
	"otto/internal/workspaces"
)

// SpawnContext is resolved by the manager, never a caller-selected bundle path.
// Kept at this layer's boundary so materialization does not depend on the PTY
// manager. Daemon composition converts the manager's corresponding value.
type SpawnContext struct {
	Namespace      string
	ProviderHome   *string
	ExtraContextMD string
}

// scoped preserves the source safe_component predicate, which is deliberately
// broader than library skill-name validation. Never mutate the shared engine's
// root: simultaneous session namespaces must remain independent.
func (e *Engine) scoped(scope *SpawnContext) (*Engine, *string, bool) {
	if scope == nil {
		return e, nil, true
	}
	namespace := scope.Namespace
	if namespace == "" || namespace == "." || namespace == ".." || strings.ContainsAny(namespace, "/\\\x00") {
		return nil, nil, false
	}
	child := &Engine{o: e.o}
	child.o.ContextRoot = filepath.Join(e.o.ContextRoot, "sessions", namespace)
	return child, scope.ProviderHome, true
}

// BeforeSpawn implements the source Provisioner pre-spawn behavior. Hook
// failures are best effort and yield an empty injection; direct materialization
// still exposes its own errors to HTTP callers. A nil scope uses the ordinary
// provider/cwd bundle root.
func (e *Engine) BeforeSpawn(ctx context.Context, ws workspaces.Workspace, cwd, provider string, scope *SpawnContext) Injection {
	engine, home, ok := e.scoped(scope)
	if !ok {
		return Injection{}
	}
	cfg := workspacehttp.ConfigFromSettings(ws.Settings)
	if scope != nil && scope.ExtraContextMD != "" {
		cfg.ExtraContextMD += "\n\n" + scope.ExtraContextMD
	}
	_, injection, err := engine.Provision(ctx, cfg, cwd, provider, home)
	if err != nil {
		engine.warn(engine.o.ContextRoot, err)
		return Injection{}
	}
	return injection
}

// ResumeSession recomputes injection from an existing bundle only. It neither
// reads current workspace settings nor rematerializes library changes.
func (e *Engine) ResumeSession(cwd, provider string, scope *SpawnContext) Injection {
	engine, home, ok := e.scoped(scope)
	if !ok {
		return Injection{}
	}
	return engine.ResumeInjection(cwd, provider, home)
}
