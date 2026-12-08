package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/plugins/httpapi"
	"otto/internal/plugins/supervisor"
	"otto/internal/state"
	"otto/internal/transcript"
)

func composePlugins(store *state.Store, tokens *auth.Repo, grants *access.GrantsRepo, dir string, options BootOptions) (*supervisor.Manager, http.Handler, error) {
	return composePluginsWithDependencies(store, tokens, grants, dir, options, supervisor.Dependencies{})
}

func composePluginsWithDependencies(store *state.Store, tokens *auth.Repo, grants *access.GrantsRepo, dir string, options BootOptions, dependencies supervisor.Dependencies) (*supervisor.Manager, http.Handler, error) {
	// A real listener's URL is required. Handler-only fixtures do not silently
	// point plugin callbacks at the installed daemon or an invented port.
	if options.pluginHostAPI == "" {
		return nil, nil, nil
	}
	// Snapshot the selected daemon environment once. A non-nil empty slice
	// means isolated/empty, and neither caller nor child mutation can alter it.
	environment := options.Environment
	if environment == nil {
		environment = os.Environ()
	}
	environment = append([]string{}, environment...)
	options.Environment = environment
	dependencies.Environ = func() []string { return append([]string{}, environment...) }
	home := pluginSourcesHome(options, dir)
	manager, e := supervisor.New(supervisor.Config{PluginsHome: home, DataDir: dir, HostAPI: options.pluginHostAPI}, supervisor.NewSQLiteRegistry(store.Reader, store.Writer), dependencies)
	if e != nil {
		return nil, nil, e
	}
	agents := options.PluginAgents
	if agents == nil {
		agents = defaultPluginAgents(nil, environment, os.TempDir())
	}
	agents, e = ownPluginCodex(manager.Context(), agents)
	if e != nil {
		manager.Close()
		return nil, nil, e
	}
	host := httpapi.NewSQLHost(store, options.Secrets, agents)
	handler, e := httpapi.New(httpapi.Options{Context: manager.Context(), Manager: manager, Tokens: tokens, Grants: grants, Store: store, Host: host})
	if e != nil {
		if owned, ok := agents.(httpapi.HeadlessAgents); ok {
			_ = owned.Close(context.Background())
		}
		manager.Close()
		return nil, nil, e
	}
	return manager, handler, nil
}

// The actual default host keeps the same captured process inputs as plugin
// sidecars; test-only CodexBinary/Env injection must not be required for parity.
func defaultPluginAgents(claude httpapi.ClaudeRunner, environment []string, tempDir string) httpapi.HeadlessAgents {
	if environment == nil {
		environment = os.Environ()
	}
	return httpapi.HeadlessAgents{Claude: claude, Env: append([]string{}, environment...), TempDir: tempDir}
}

func dispatchPlugins(next, plugins http.Handler) http.Handler {
	if plugins == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if httpapi.Handles(r.URL.EscapedPath()) {
			plugins.ServeHTTP(w, r)
		} else {
			next.ServeHTTP(w, r)
		}
	})
}

// pluginSourcesHome follows source boot/build.rs: an explicit source-home
// override (including the empty current-directory spelling), otherwise the
// captured daemon home and finally its data directory when home is unavailable.
func pluginSourcesHome(options BootOptions, dir string) string {
	if options.PluginsHome != "" {
		return options.PluginsHome
	}
	environment := options.Environment
	if environment == nil {
		environment = os.Environ()
	}
	home, available := "", false
	if options.Home != nil {
		home, available = options.Home()
	}
	if configured, ok := capturedMCPLookup(environment, home)("OTTO_PLUGINS_HOME"); ok {
		if configured == "" {
			// Config requires a nonempty directory; '.' is the same source
			// current-directory location without writing outside this choice.
			return "."
		}
		return configured
	}
	if !available || home == "" {
		home = dir
	}
	return transcript.JoinPath(home, "otto-plugins")
}

// Only an unowned HeadlessAgents configuration is adopted. Custom runners stay
// borrowed; a typed nil is rejected explicitly before any process can start.
func ownPluginCodex(ctx context.Context, agents httpapi.AgentRunner) (httpapi.AgentRunner, error) {
	switch runner := agents.(type) {
	case httpapi.HeadlessAgents:
		return httpapi.WithOwnedCodex(ctx, runner)
	case *httpapi.HeadlessAgents:
		if runner == nil {
			return nil, errors.New("plugin HeadlessAgents configuration is nil")
		}
		return httpapi.WithOwnedCodex(ctx, *runner)
	}
	return agents, nil
}
