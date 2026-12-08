package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"otto/internal/e2eprotocol"
	"path/filepath"
	"strconv"

	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/dbhttp"
	"otto/internal/dbviewer"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/skillinline"
	"otto/internal/state"
)

// This composition borrows the actual database and session lifetimes. The host
// first closes DB admission (cancelling/joining assistant operations, including
// detached Explain), then joins this retained turn service before manager/store.
// Close itself fences/joins turns; it does not cancel active user turns.
type databaseAssistantRuntime struct {
	registry  *dbviewer.AssistRegistry
	assistant *dbviewer.Assistant
	public    http.Handler
	turns     *agentrun.Service
	skills    *skillinline.Resolver
}

func composeDatabaseAssistant(ctx context.Context, store *state.Store, database *databaseRuntime, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, library *contextengine.Library, apiOrigin string, options BootOptions) (*databaseAssistantRuntime, error) {
	if ctx == nil || store == nil || database == nil || database.db == nil || manager == nil || providers == nil || bus == nil || library == nil {
		return nil, errors.New("database assistant requires actual lifetime, state, database, manager, providers, events and owned context library")
	}
	// Server.NewWithOptions allocates its actual listener before composition.
	// Never silently embed the installed/default port in a q script.
	origin, err := url.Parse(apiOrigin)
	if err != nil || origin.Scheme != "http" || origin.Hostname() == "" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" {
		return nil, errors.New("database assistant requires the actual bound HTTP API origin")
	}
	port, err := strconv.ParseUint(origin.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil, errors.New("database assistant requires a nonzero bound API port")
	}
	if options.Home == nil {
		return nil, errors.New("database assistant requires explicit owned HOME")
	}
	home, ok := options.Home()
	if !ok || !filepath.IsAbs(home) {
		return nil, errors.New("database assistant requires explicit absolute owned HOME")
	}
	dir, err := ownedStateDirectory(ctx, store)
	if err != nil {
		return nil, err
	}
	resolver, err := providerresolve.New(store, providers)
	if err != nil {
		return nil, err
	}
	skills, err := skillinline.New(library, home)
	if err != nil {
		return nil, err
	}
	registry, err := dbviewer.NewAssistRegistry(database.db)
	if err != nil {
		return nil, err
	}
	public, err := dbhttp.NewAssistTool(registry)
	if err != nil {
		return nil, err
	}
	offline, _ := orchestratorLookup(options)("OTTO_E2E")
	turns := agentrun.NewServiceWithOptions(manager, agentrun.ServiceOptions{OfflineE2E: e2eprotocol.Enabled(offline), TempDir: os.TempDir()})
	assistant, err := dbviewer.NewAssistant(dbviewer.AssistantOptions{Registry: registry, Manager: manager, Turns: turns, Providers: resolver, Skills: skills, Events: bus, DataDir: dir, Home: home, Port: uint16(port)})
	if err != nil {
		return nil, err
	}
	return &databaseAssistantRuntime{registry: registry, assistant: assistant, public: public, turns: turns, skills: skills}, nil
}

// Call after the database lifetime has cancelled/joined accepted operations.
// There is no timeout that could report success while startup cleanup survives.
func (r *databaseAssistantRuntime) Close() error {
	if r == nil {
		return nil
	}
	return r.turns.Close(context.Background())
}
