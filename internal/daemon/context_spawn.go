package daemon

import (
	"context"
	"path/filepath"

	"otto/internal/contextengine"
	"otto/internal/repomap"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Both HTTP materialization and session spawning use the profile's actual
// library and bundle root, never a second copy under the installation's HOME.
func ownedContext(ctx context.Context, store *state.Store, options BootOptions) (*contextengine.Library, *contextengine.Engine, error) {
	if options.contextLibrary != nil && options.contextEngine != nil {
		return options.contextLibrary, options.contextEngine, nil
	}
	dir, err := ownedStateDirectory(ctx, store)
	if err != nil {
		return nil, nil, err
	}
	library := contextengine.NewLibrary(filepath.Join(dir, "library"))
	env := libraryEnvironment(options)
	warn := func(action string, err error) {
		if options.Logger != nil {
			options.Logger.Warn(action, "error", err)
		}
	}
	engine, err := contextengine.New(contextengine.Options{Library: library, ContextRoot: filepath.Join(dir, "context"), Env: env, RepoMap: repomap.ForContext, Warn: warn})
	return library, engine, err
}

func newContextSpawnHook(ctx context.Context, store *state.Store, options BootOptions) (sessionmanager.PreSpawnHook, error) {
	_, engine, err := ownedContext(ctx, store, options)
	if err != nil {
		return nil, err
	}
	return sessionmanager.PreSpawnHookFunc(func(ctx context.Context, ws workspaces.Workspace, cwd, provider string, scope *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		var selected *contextengine.SpawnContext
		if scope != nil {
			selected = &contextengine.SpawnContext{Namespace: scope.Namespace, ProviderHome: scope.ProviderHome, ExtraContextMD: scope.ExtraContextMD}
		}
		injection := engine.BeforeSpawn(ctx, ws, cwd, provider, selected)
		return sessionmanager.Injection{Args: injection.Args, Env: injection.Env}, nil
	}), nil
}
