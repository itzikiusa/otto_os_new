package daemon

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"otto/internal/accountsrepo"
	"otto/internal/activityrepo"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/filesystemhttp"
	"otto/internal/meta"
	"otto/internal/namethemesrepo"
	"otto/internal/notifications"
	"otto/internal/outputscanners"
	"otto/internal/secretpaths"
	"otto/internal/sessionmanager"
	"otto/internal/sessionshttp"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
)

var sessionRoutes = []authRoute{
	{"/api/v1/sessions", []string{"GET", "HEAD"}},
	{"/api/v1/sessions/bulk", []string{"POST"}},
	{"/api/v1/app/kill-sessions", []string{"POST"}},
	{"/api/v1/workspaces/:id/sessions", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/workspaces/:id/sessions/open", []string{"POST"}},
	{"/api/v1/workspaces/:id/broadcast", []string{"POST"}},
	{"/api/v1/workspaces/:id/relay", []string{"POST"}},
	{"/api/v1/sessions/:id", []string{"GET", "HEAD", "PATCH", "DELETE"}},
	{"/api/v1/sessions/:id/restart", []string{"POST"}},
	{"/api/v1/sessions/:id/resume", []string{"POST"}},
	{"/api/v1/sessions/:id/archive", []string{"POST"}},
	{"/api/v1/sessions/:id/unarchive", []string{"POST"}},
	{"/api/v1/sessions/:id/kill", []string{"POST"}},
	{"/api/v1/sessions/:id/input", []string{"POST"}},
	{"/api/v1/sessions/:id/message", []string{"POST"}},
	{"/api/v1/sessions/:id/control", []string{"GET", "HEAD"}},
	{"/api/v1/sessions/:id/control/requests", []string{"GET", "HEAD"}},
	{"/api/v1/sessions/:id/control/requests/:request_id/answer", []string{"POST"}},
	{"/api/v1/sessions/:id/control/attach", []string{"POST"}},
	{"/api/v1/sessions/:id/control/turn", []string{"POST"}},
	{"/api/v1/sessions/:id/control/interrupt", []string{"POST"}},
	{"/api/v1/sessions/:id/control/resume", []string{"POST"}},
	{"/api/v1/sessions/:id/screen", []string{"GET", "HEAD"}},
	{"/api/v1/sessions/:id/wait", []string{"GET", "HEAD"}},
	{"/api/v1/sessions/:id/files/browse", []string{"GET", "HEAD"}},
	{"/api/v1/sessions/:id/files/read", []string{"GET", "HEAD"}},
	{"/api/v1/sessions/:id/slash-commands", []string{"GET", "HEAD"}},
	{"/api/v1/sessions/:id/network", []string{"GET", "HEAD"}},
}

var adminSessionRoutes = []authRoute{
	{"/api/v1/admin/sessions", []string{"GET", "HEAD"}},
	{"/api/v1/admin/sessions/:id/terminate", []string{"POST"}},
	{"/api/v1/admin/sessions/:id/remove", []string{"POST"}},
}

func mountSessions(ctx context.Context, router *gin.Engine, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, providers *meta.Registry, bus *events.Bus, options BootOptions) (*sessionmanager.Manager, func(), error) {
	dir, err := ownedStateDirectory(ctx, store)
	if err != nil {
		return nil, nil, err
	}
	holderConfig, err := sessionHolderConfig(dir, options)
	if err != nil {
		return nil, nil, err
	}
	home, _ := os.UserHomeDir()
	if options.Home != nil {
		if selected, ok := options.Home(); ok {
			home = selected
		}
	}
	contextHook, err := newContextSpawnHook(ctx, store, options)
	if err != nil {
		return nil, nil, err
	}
	noticeRepo, err := notifications.New(store)
	if err != nil {
		return nil, nil, err
	}
	noticeService, err := notifications.NewService(noticeRepo, bus)
	if err != nil {
		return nil, nil, err
	}
	scanners, err := outputscanners.New(ctx, outputscanners.Options{Notifications: noticeService, Logger: options.Logger})
	if err != nil {
		return nil, nil, err
	}
	nativeVersion := options.Version
	if nativeVersion == "" {
		nativeVersion = BuildVersion
	}
	sessionRepo := sessionsrepo.New(store)
	manager := sessionmanager.New(sessionRepo, bus, providers, sessionmanager.Options{
		DataDir: dir, Home: home, IngestBase: options.apiOrigin, Holders: holderConfig,
		MCP: options.sessionMCP, Auth: tokens, NativeClientVersion: nativeVersion,
		Settings:             decodedSettings{repo: settings.New(store)},
		Activity:             activityrepo.New(store),
		PreSpawnHook:         contextHook,
		OutputScanner:        scanners,
		ProviderAccounts:     accountsrepo.New(store),
		ProviderAccountsRoot: filepath.Join(dir, "provider-accounts"),
		NameThemes:           namethemesrepo.New(store),
	})
	scanners.SetManager(manager)
	shutdown, cancel := context.WithCancel(ctx)
	stopIdleMaintenance := manager.StartIdleMaintenance(shutdown)
	stop := func() {
		cancel()
		stopIdleMaintenance()
		drain, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		var err error
		if options.RetireSessionsOnClose {
			_, err = manager.ShutdownAndRetire(drain)
		} else {
			_, _, err = manager.ShutdownForRestart(drain)
		}
		if err != nil && options.Logger != nil {
			options.Logger.Warn("session shutdown failed", "error", err)
		}
	}
	resolve := func(r *http.Request) (auth.Context, error) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(r.Context(), header[7:])
	}
	sessionPolicy := sessionshttp.NewPolicy(store, func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) })
	readEnvironment := capturedSessionReadEnvironment(options.Environment)
	handler, err := sessionshttp.New(sessionshttp.Options{
		Manager: manager, Sessions: sessionRepo, Workspaces: workspaces.New(store), Events: bus, Shutdown: shutdown, Resolve: resolve,
		Policy:       sessionPolicy,
		Files:        filesystemhttp.NewSessionFiles(dir, secretpaths.NewProtectedSet(secretpaths.Env{Home: home, DataDir: dir, LogDir: options.logDir})),
		NetworkStore: store,
		SlashRoots: func() (string, string) {
			selectedHome, ok := readEnvironment("HOME")
			if !ok {
				selectedHome = "/"
			}
			codex, ok := readEnvironment("CODEX_HOME")
			if !ok {
				if selectedHome == "" {
					codex = ".codex"
				} else {
					codex = strings.TrimRight(selectedHome, "/") + "/.codex"
				}
			}
			return selectedHome, codex
		},
	})
	if err != nil {
		stop()
		return nil, nil, err
	}
	// Auxiliary reads borrow session/state authority and captured filesystem
	// roots. Join accepted auth/query/scan work before stopping those owners.
	auxiliary, err := newBorrowedHTTP(shutdown, sessionAuxiliaryHTTP(handler, tokens, policy))
	if err != nil {
		stop()
		return nil, nil, err
	}
	stopManager := stop
	stop = func() { auxiliary.Close(); stopManager() }
	installSessionAuxiliaryFallback(router, auxiliary)
	for _, route := range sessionRoutes {
		selected := handler
		if strings.Contains(route.path, "/files/") || strings.HasSuffix(route.path, "/slash-commands") || strings.HasSuffix(route.path, "/network") {
			selected = auxiliary
		}
		for _, method := range route.methods {
			router.Handle(method, route.path, gin.WrapH(selected))
		}
	}
	admin, err := sessionshttp.NewAdmin(sessionshttp.AdminOptions{Store: store, Manager: manager, Audit: audit.New(store), Resolve: resolve, Policy: sessionPolicy})
	if err != nil {
		stop()
		return nil, nil, err
	}
	for _, route := range adminSessionRoutes {
		for _, method := range route.methods {
			router.Handle(method, route.path, gin.WrapH(admin))
		}
	}
	return manager, stop, nil
}

// Preserve source dirs_home/codex_home OS environment presence independently
// from the selected application profile Home. Snapshot once before ingress.
func capturedSessionReadEnvironment(environment []string) func(string) (string, bool) {
	if environment == nil {
		environment = os.Environ()
	}
	values := map[string]string{}
	for _, entry := range environment {
		key, value, ok := strings.Cut(entry, "=")
		if _, seen := values[key]; ok && !seen {
			values[key] = value
		}
	}
	return func(key string) (string, bool) { value, ok := values[key]; return value, ok }
}
