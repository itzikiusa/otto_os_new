package daemon

import (
	"context"
	"net/http"
	"os"
	"otto/internal/activityrepo"
	"otto/internal/agenttasksnudge"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/sessiontranscripthttp"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"otto/internal/transcript"
	"otto/internal/transcript/filecache"
	"otto/internal/transcript/history"
	"otto/internal/transcript/livetail"
	"otto/internal/workgraph"
	"otto/internal/workgraph/artifacts"
	"otto/internal/workgraph/projector"
	"otto/internal/workspaces"
	"strings"
	"sync"
)

// transcriptRuntime owns the concrete transcript host services. The manager,
// store and event bus are borrowed and outlive Close on every constructor path.
type transcriptRuntime struct {
	handler   http.Handler
	cancel    context.CancelFunc
	once      sync.Once
	graph     *workgraph.Service
	projector *projector.SessionProjector
	mirror    *artifacts.Mirror
	cache     *filecache.Cache
	live      *livetail.Service
	index     *history.Indexer
	nudge     *agenttasksnudge.Service
}

func (s *transcriptRuntime) Close() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		s.cancel()
		if s.live != nil {
			s.live.Close()
		}
		if s.index != nil {
			s.index.Close()
		}
		if s.nudge != nil {
			s.nudge.Close()
		}
		if s.projector != nil {
			s.projector.Close()
		}
		if s.mirror != nil {
			s.mirror.Close()
		}
		if s.cache != nil {
			s.cache.Close()
		}
	})
}
func transcriptEnvironment(options BootOptions) transcript.RootsEnv {
	if options.ProviderHost.LookupEnv == nil {
		return transcript.RootsEnvFromProcess()
	}
	lookup := func(name string) string { v, _ := options.ProviderHost.LookupEnv(name); return v }
	env := transcript.RootsEnv{Explicit: lookup(transcript.RootsEnvironment)}
	isolated := strings.TrimSpace(lookup("OTTO_E2E"))
	env.Isolated = isolated == "1" || strings.EqualFold(isolated, "true")
	if home := lookup("CODEX_HOME"); home != "" {
		env.CodexHome = &home
	}
	return env
}
func composeTranscripts(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus, options BootOptions) (*transcriptRuntime, error) {
	return composeTranscriptsWithArchive(parent, store, tokens, policy, manager, bus, options, nil)
}

func composeTranscriptsWithArchive(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus, options BootOptions, archive transcript.ArchivePlanner) (runtime *transcriptRuntime, err error) {
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	if options.Home != nil {
		if v, ok := options.Home(); ok {
			home = v
		}
	}
	ctx, cancel := context.WithCancel(parent)
	s := &transcriptRuntime{cancel: cancel}
	defer func() {
		if err != nil {
			s.Close()
		}
	}()
	sessions := sessionsrepo.New(store)
	s.graph = workgraph.New(workgraph.NewRepo(store), bus)
	s.mirror, err = artifacts.New(ctx, s.graph)
	if err != nil {
		return nil, err
	}
	s.projector, err = projector.NewSessions(ctx, s.graph, sessions, workspaces.New(store), bus)
	if err != nil {
		return nil, err
	}
	s.cache = filecache.New(ctx)
	s.live, err = livetail.New(livetail.Options{Mirror: s.mirror, Shutdown: ctx, Manager: manager, Events: bus, DataDir: dir})
	if err != nil {
		return nil, err
	}
	env := transcriptEnvironment(options)
	s.index, err = history.NewIndexer(ctx, history.NewIndexRepo(store), bus, history.RootConfig{Env: env, Home: home, DataDir: dir})
	if err != nil {
		return nil, err
	}
	activity := activityrepo.New(store)
	s.nudge, err = agenttasksnudge.New(ctx, manager, activity, bus)
	if err != nil {
		return nil, err
	}
	resolve := func(r *http.Request) (auth.Context, error) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(r.Context(), header[7:])
	}
	s.handler, err = sessiontranscripthttp.New(sessiontranscripthttp.Options{Archive: archive, Mirror: s.mirror, Activity: activity, Nudge: s.nudge, Events: bus, Index: s.index, Live: s.live, Manager: manager, Sessions: sessions, DataDir: dir, Home: home, Roots: env, Cache: s.cache, Resolve: resolve, Policy: sessiontranscripthttp.NewPolicy(store, func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) })})
	if err != nil {
		return nil, err
	}
	s.index.Spawn(nil)
	return s, nil
}

var transcriptRoutes = []string{
	"/api/v1/sessions/:id/transcript",
	"/api/v1/sessions/:id/transcript/touch",
	"/api/v1/sessions/:id/transcript/images/:img_id",
	"/api/v1/sessions/:id/transcript/tool/:tool_id",
	"/api/v1/sessions/:id/artifacts",
	"/api/v1/sessions/:id/artifacts/:artifact_id",
	"/api/v1/sessions/:id/tasks",
	"/api/v1/sessions/:id/inbox",
	"/api/v1/workspaces/:wid/transcript/touch",
	"/api/v1/workspaces/:wid/history",
	"/api/v1/workspaces/:wid/history/page",
	"/api/v1/workspaces/:wid/history/transcript",
	"/api/v1/workspaces/:wid/history/artifacts",
	"/api/v1/workspaces/:wid/history/transcript/images/:img_id",
	"/api/v1/workspaces/:wid/history/import",
	"/api/v1/workspaces/:wid/history/rescan",
}

func dispatchTranscripts(next http.Handler, s *transcriptRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, pattern := range transcriptRoutes {
			if matchedRoute(r.URL.EscapedPath(), pattern) {
				telemetryrequest.SelectedRoute(r, pattern)
				s.handler.ServeHTTP(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
