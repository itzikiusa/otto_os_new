package sessionmanager

import (
	"context"
	"log/slog"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

// Injection is the owned native CLI context load arguments/environment.
// The actual contextengine adapter belongs to daemon composition.
type Injection struct {
	Args []string
	Env  [][2]string
}
type SpawnContext struct {
	Namespace      string
	ProviderHome   *string
	ExtraContextMD string
}
type PreSpawnHook interface {
	BeforeSpawn(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error)
}
type PreSpawnHookFunc func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error)

func (f PreSpawnHookFunc) BeforeSpawn(ctx context.Context, ws workspaces.Workspace, cwd, provider string, scope *SpawnContext) (Injection, error) {
	return f(ctx, ws, cwd, provider, scope)
}
func (m *Manager) provision(ctx context.Context, ws workspaces.Workspace, row sessionmodel.Session, spec *pty.CommandSpec, account *launchAccount) error {
	if m.options.PreSpawnHook == nil {
		return nil
	}
	project, e := m.repo.ProjectContext(ctx, row.WorkspaceID, row.Meta)
	if e != nil {
		return e
	}
	var scope *SpawnContext
	if project != nil || account != nil {
		scope = &SpawnContext{Namespace: row.ID}
		if project != nil {
			scope.ExtraContextMD = *project
		}
		if account != nil {
			home := account.home
			scope.ProviderHome = &home
		}
	}
	injection, e := m.options.PreSpawnHook.BeforeSpawn(ctx, ws, row.CWD, row.Provider, scope)
	if e != nil {
		slog.Warn("context provisioning failed", "session", row.ID, "error", e)
		return nil
	}
	spec.Args = append(spec.Args, injection.Args...)
	spec.Env = append(spec.Env, injection.Env...)
	return nil
}
