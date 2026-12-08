package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/filesystemhttp"
	"otto/internal/lsp"
	"otto/internal/lsphttp"
	"otto/internal/ownedcommand"
	"otto/internal/secretpaths"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"strings"
)

// LSPAdapters is a trusted private stdio seam, never a request or setting. The
// captured registry, shared auth/state and root policy cannot be overridden.
type LSPAdapters struct{ Spawn lsp.Spawner }

func cloneLSPAdapters(in *LSPAdapters) *LSPAdapters {
	if in == nil {
		return nil
	}
	out := *in
	return &out
}

type lspRuntime struct {
	handler  *lsphttp.Handler
	pool     *lsp.Pool
	executor *ownedcommand.Executor
	manager  *sessionmanager.Manager
}

func composeLSP(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, manager *sessionmanager.Manager, environment []string, home string, logDir string, logger *slog.Logger, adapters *LSPAdapters) (owned *lspRuntime, err error) {
	if parent == nil || store == nil || tokens == nil || policy.store != store || policy.grants == nil || manager == nil || !manager.DependenciesMatch(store, bus) || environment == nil || home == "" {
		return nil, errors.New("LSP composition requires actual shared state, manager, policy, captured environment and HOME")
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	env := append(append([]string{}, environment...), "HOME="+home)
	if logDir == "" {
		for _, entry := range environment {
			if key, value, ok := strings.Cut(entry, "="); ok && key == "OTTO_LOG_DIR" {
				logDir = value
			}
		}
	}
	r := &lspRuntime{manager: manager}
	defer func() {
		if err != nil {
			_ = r.Close(context.Background())
		}
	}()
	var spawn lsp.Spawner
	if adapters != nil {
		spawn = adapters.Spawn
	}
	if spawn == nil {
		r.executor, e = ownedcommand.NewExecutor(parent, ownedcommand.ExecutorOptions{Environment: env, TempDir: dir})
		if e != nil {
			return nil, e
		}
		spawn, e = lsp.NewProcessSpawner(parent, r.executor, logger)
		if e != nil {
			return nil, e
		}
	}
	r.pool, e = lsp.NewPool(parent, lsp.PoolOptions{Spawn: spawn})
	if e != nil {
		return nil, e
	}
	r.handler, e = lsphttp.New(parent, lsphttp.Options{Store: store, Registry: lsp.NewRegistry(env), Pool: r.pool, Sessions: manager, DataDir: dir, Protected: secretpaths.NewProtectedSet(secretpaths.Env{Home: home, DataDir: dir, LogDir: logDir}), Resolve: memoryHTTPResolve(tokens), Authenticate: tokens.Authenticate, Authorize: func(request *http.Request, a auth.Context) error { return policy.managedWrite(request, a) },
		ScratchRoot: filesystemhttp.ScratchRootAccess(filesystemhttp.ScratchesHome(home, lookupEnvFrom(environment))),
	})
	if e != nil {
		return nil, e
	}
	return r, nil
}
func (r *lspRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if r.handler != nil {
		if e := r.handler.Close(ctx); e != nil {
			return e
		}
	} else if r.pool != nil {
		if e := r.pool.Close(ctx); e != nil {
			return e
		}
	}
	if r.executor != nil {
		return r.executor.Close(ctx)
	}
	return nil
}
func dispatchLSP(next http.Handler, r *lspRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if r != nil && r.handler.Handles(request) {
			r.handler.ServeHTTP(w, request)
			return
		}
		next.ServeHTTP(w, request)
	})
}
