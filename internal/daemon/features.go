package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"otto/internal/auth"
	"otto/internal/connectioncmd"
	"otto/internal/connectionruntime"
	"otto/internal/connectionsessions"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/filesystemhttp"
	"otto/internal/libraryhttp"
	"otto/internal/namethemeshttp"
	"otto/internal/namethemesrepo"
	"otto/internal/sourceexec"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/workspacehttp"
	"otto/internal/workspaces"
)

type resolvedFeatureKey struct{}

// mountedFeatures retains the actual shared route admission wrapper so
// additional connection routes keep auth -> scratch -> feature ordering.
type mountedFeatures struct {
	profiles   connectionshttp.ProfileExporter
	localDebug *localDebugController
	nativeDB   *nativeDBTester
	sftp       *sftpHTTPRuntime
	mount      func([]authRoute, http.Handler)
}

func mountFeatures(ctx context.Context, router *gin.Engine, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, options BootOptions, sessionRuntime *connectionsessions.Runtime, packages *spa.FirstPartyPluginUI) (mountedFeatures, error) {
	dir, err := ownedStateDirectory(ctx, store)
	if err != nil {
		return mountedFeatures{}, err
	}
	home := options.Home
	if home == nil {
		home = func() (string, bool) { v, e := os.UserHomeDir(); return v, e == nil && v != "" }
	}
	scratchHome, ok := home()
	if !ok {
		scratchHome = dir
	}
	repo := workspaces.New(store)
	if _, err = repo.EnsureScratch(ctx, scratchHome); err != nil {
		return mountedFeatures{}, err
	}
	credentials := options.Secrets
	if credentials == nil {
		credentials = ownedCredentials(dir)
	}
	resolve := func(r *http.Request) (auth.Context, error) {
		if a, ok := r.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return a, nil
		}
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		a, e := tokens.Authenticate(r.Context(), header[7:])
		if e != nil {
			return a, e
		}
		if a.MCPOnly {
			return a, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			return a, forbidden(detail)
		}
		return a, nil
	}
	requestGuard := func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) }
	themes, err := namethemeshttp.New(namethemeshttp.Options{Repo: namethemesrepo.New(store), Resolve: resolve, Policy: namethemeshttp.NewPolicy(store, requestGuard)})
	if err != nil {
		return mountedFeatures{}, err
	}
	for _, route := range nameThemeRoutes {
		for _, method := range route.methods {
			router.Handle(method, route.path, gin.WrapH(themes))
		}
	}
	workspaceOptions := workspacehttp.Options{Repo: repo, Resolve: resolve, Policy: workspacehttp.NewPolicy(store, requestGuard), Home: home}
	ws, err := workspacehttp.New(workspaceOptions)
	if err != nil {
		return mountedFeatures{}, err
	}
	connectionResolve := func(r *http.Request) (auth.Context, error) {
		a, e := resolve(r)
		if e != nil {
			return a, e
		}
		read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
		agent := a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPOnly || a.Scope != nil
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: agent, RootWithheld: agent && !read}))
		return a, policy.managedWrite(r, a)
	}
	probeOptions := func() connectionruntime.Options {
		return connectionruntime.Options{Executor: options.ProbeExecutor, Terminal: connectionTerminal(options)}
	}
	nativeDB := newNativeDBTester()
	connectionRepo := connectionsrepo.New(store)
	connectionPolicy := connectionshttp.NewPolicy(store)
	connections, err := connectionshttp.New(connectionshttp.Options{Repo: connectionRepo, Secrets: credentials, Policy: connectionPolicy, Resolve: connectionResolve, Validate: connectioncmd.Validate,
		Open:         sessionRuntime.Open,
		NativeDBTest: nativeDB.Test, ForgetSecret: nativeDB.ForgetSecret, CloseConnection: nativeDB.CloseConnection,
		// Source CLI probes remain for SSH/custom connections.
		Test: func(ctx context.Context, _ auth.Context, c connectionsrepo.Connection, secret *string) (connectionshttp.TestResponse, error) {
			return connectionruntime.Probe(ctx, c, secret, probeOptions())
		},
		TestUnsaved: func(ctx context.Context, _ auth.Context, kind connectionsrepo.ConnectionKind, params json.RawMessage) (connectionshttp.TestResponse, error) {
			return connectionruntime.Probe(ctx, connectionsrepo.Connection{Kind: kind, Params: params}, nil, probeOptions())
		},
		KeyPermissionsWarning: func(params json.RawMessage) *string {
			h, _ := home()
			return connectionruntime.KeyPermissionsWarning(params, h)
		},
	})
	if err != nil {
		return mountedFeatures{}, err
	}

	protect := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a, e := resolve(r)
			if e != nil {
				WriteProblem(w, e)
				return
			}
			if !scratchPathAllowed(r.URL.EscapedPath()) {
				w.WriteHeader(404)
				return
			}
			h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, a)))
		})
	}
	mount := func(routes []authRoute, h http.Handler) {
		protected := protect(h)
		for _, route := range routes {
			for _, method := range route.methods {
				router.Handle(method, route.path, gin.WrapH(protected))
			}
		}
	}

	mount(workspaceRoutes, ws)
	// Library stays at source's dataDir/library. Generated provider bundles are
	// deliberately relocated from HOME/.otto/context into the owned profile.
	library, engine, err := ownedContext(ctx, store, options)
	if err != nil {
		return mountedFeatures{}, err
	}
	env := libraryEnvironment(options)
	contexts, err := workspacehttp.NewContext(workspacehttp.ContextOptions{Options: workspaceOptions, Engine: engine})
	if err != nil {
		return mountedFeatures{}, err
	}
	soul, err := workspacehttp.NewDefaultSoul(workspacehttp.DefaultSoulOptions{Options: workspaceOptions, Library: library})
	if err != nil {
		return mountedFeatures{}, err
	}
	mount(contextRoutes, contexts)
	mountRepoRules(store, policy, mount, resolve)
	mountNetworkProfiles(store, policy, mount, resolve)
	mount(defaultSoulRoutes, soul)
	tempRoot := filepath.Join(dir, "tmp")
	if err = os.MkdirAll(tempRoot, 0700); err != nil {
		return mountedFeatures{}, err
	}
	var inventory skillInventoryReader
	if flag, _ := env("OTTO_ENABLE_INSTALLED_SKILLS_FILE_INVENTORY"); flag == "1" {
		inventory = installedSkillsInventory(ctx, packages, tempRoot)
	}
	libraries, err := libraryhttp.New(libraryhttp.Options{Library: library, Resolve: resolve, Policy: libraryhttp.NewPolicy(store, requestGuard), Env: env, TempDir: tempRoot, SkillInventory: inventory, Warn: func(action string, e error) {
		if options.Logger != nil {
			options.Logger.Warn(action, "error", e)
		}
	}})
	if err != nil {
		return mountedFeatures{}, err
	}
	// The component owns extraction/method precedence, including the static
	// POST import route shadowing a skill literally named "import". No scratch
	// family applies to global library paths, so do not pre-authenticate here.
	for _, route := range libraryRoutes {
		for _, method := range route.methods {
			router.Handle(method, route.path, gin.WrapH(libraries))
		}
	}
	mount(connectionRoutes, connections)
	logDir := options.logDir
	if logDir == "" {
		logDir = os.Getenv("OTTO_LOG_DIR")
	}
	var ideRepos filesystemhttp.WorkspaceRepoPathLister
	if builtinGitDisabled(options) {
		ideRepos = filesystemhttp.NewNeutralWorkspaceRepoPathLister()
	} else {
		ideRepos = newDaemonIDEWorkspaceRepoLister(store)
	}
	scratches := filesystemhttp.NewScratches(store, filesystemhttp.ScratchesHome(scratchHome, lookupEnvFrom(options.Environment)), dir, requestGuard)
	projectPolicy := scratches.ProjectPolicy(filesystemhttp.NewIDEProjectPolicy(store, ideRepos))
	fs, err := filesystemhttp.New(filesystemhttp.Options{
		Resolve: resolve, Authorize: filesystemhttp.NewPolicy(store), Home: home, DataDir: dir, LogDir: logDir,
		IDEProject: projectPolicy, Scratches: scratches, IDEState: store,
	})
	if err != nil {
		return mountedFeatures{}, err
	}
	debugAuthority, canResolveDebug := fs.(filesystemhttp.IDELocalDebugAuthority)
	if packages != nil && !canResolveDebug {
		return mountedFeatures{}, core.Error{Kind: core.Internal, Detail: "filesystem does not expose the IDE debugger target authority"}
	}
	mount(filesystemRoutes, fs)
	mount([]authRoute{{"/api/v1/ide/projects", []string{"GET", "HEAD"}}}, ideProjectsList(store, home, dir, logDir, ideRepos, scratches))
	mount([]authRoute{{"/api/v1/ide/projects", []string{"POST"}}}, ideProjectsSave(store, home, dir, logDir, policy.grants, projectPolicy))
	mount([]authRoute{{"/api/v1/ide/projects/:id", []string{"DELETE"}}}, ideProjectsDelete(store, home, dir, logDir, policy.grants, projectPolicy))
	profiles, ok := connections.(connectionshttp.ProfileExporter)
	if !ok {
		return mountedFeatures{}, core.Error{Kind: core.Internal, Detail: "connections handler does not expose its profile exporter"}
	}

	var capturedHome *string
	if selected, ok := home(); ok {
		capturedHome = &selected
	}
	sftp, err := composeSFTP(ctx, store, connectionRepo, connectionPolicy, policy.grants, connectionResolve, protect, tempRoot, capturedHome, options)
	if err != nil {
		return mountedFeatures{}, err
	}
	mount(sftpRoutes, sftp.http)
	mount(containerInventoryRoutes, newContainerInventory(dir, tempRoot, capturedHome, env, policy.grants, packages))
	var localDebug *localDebugController
	if packages != nil {
		localDebug = newLocalDebugController(ctx, debugAuthority, packages, tempRoot, resolveInstalledDelve(options.Environment), options.Environment)
		localDebug.store = store
		mount(localDebugRoutes, localDebugHTTP{controller: localDebug})
	}
	return mountedFeatures{profiles: profiles, mount: mount, nativeDB: nativeDB, sftp: sftp, localDebug: localDebug}, nil
}

// Only the daemon's captured tool directories can select a launch adapter.
func resolveInstalledDelve(environment []string) string {
	path := "/usr/bin:/bin"
	for _, item := range environment {
		if value, ok := strings.CutPrefix(item, "PATH="); ok {
			path = value
		}
	}
	var dirs []string
	for _, dir := range filepath.SplitList(path) {
		if filepath.IsAbs(dir) {
			dirs = append(dirs, dir)
		}
	}
	if len(dirs) == 0 {
		return ""
	}
	delve, err := sourceexec.ResolveProgram("dlv", "", []string{"PATH=" + strings.Join(dirs, string(os.PathListSeparator))})
	if err != nil {
		return ""
	}
	return delve
}

func (p authRoutePolicy) managedWrite(r *http.Request, a auth.Context) error {
	if r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" {
		return nil
	}
	session := a.ManagedSessionID
	if session == nil {
		session = a.MCPSessionID
	}
	if session != nil && p.sessionReadOnly(r.Context(), *session) {
		return forbidden("this agent session is read-only: it may read but not change anything")
	}
	return nil
}

func scratchPathAllowed(path string) bool {
	tail, ok := strings.CutPrefix(path, "/api/v1/workspaces/")
	if !ok {
		return true
	}
	id, tail, hasTail := strings.Cut(tail, "/")
	decoded, e := url.PathUnescape(id)
	if e == nil {
		id = decoded
	}
	if id != "scratch" || !hasTail {
		return true
	}
	switch tail {
	case "sessions", "sessions/", "broadcast", "activity/summary", "members", "workbench", "workbench/":
		return true
	}
	return false
}

var workspaceRoutes = []authRoute{
	{"/api/v1/workspaces", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/workspaces/scratch", []string{"GET", "HEAD", "PATCH", "DELETE"}},
	{"/api/v1/workspaces/:id", []string{"PATCH", "DELETE"}},
	{"/api/v1/workspaces/:id/members", []string{"GET", "HEAD", "PUT"}},
}
var connectionRoutes = []authRoute{
	{"/api/v1/connections/unsaved/test", []string{"POST"}},
	{"/api/v1/workspaces/:id/connections", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/connections/:id", []string{"PATCH", "DELETE"}},
	{"/api/v1/connections/:id/duplicate", []string{"POST"}},
	{"/api/v1/connections/:id/open", []string{"POST"}},
	{"/api/v1/connections/:id/test", []string{"POST"}},
	{"/api/v1/connections/:id/pin", []string{"PATCH"}},
}

var filesystemRoutes = []authRoute{
	{"/api/v1/scratches", []string{"GET", "HEAD"}},
	{"/api/v1/scratches/file", []string{"GET", "HEAD", "PUT"}},
	{"/api/v1/ide/environments", []string{"GET", "HEAD", "PUT"}},
	{"/api/v1/ide/run-configs", []string{"POST"}},
	{"/api/v1/ide/run-configs/:id", []string{"DELETE"}},
	{"/api/v1/ide/fs/file", []string{"GET", "HEAD", "PUT"}},
	{"/api/v1/ide/fs/tree", []string{"GET", "HEAD"}},
	{"/api/v1/ide/notebooks/kernels", []string{"POST"}},
	{"/api/v1/ide/fs/mutate", []string{"POST"}},
	{"/api/v1/ide/lsp/format", []string{"POST"}},
	{"/api/v1/ide/history/list", []string{"GET", "HEAD"}},
	{"/api/v1/ide/history/entry", []string{"GET", "HEAD"}},
	{"/api/v1/ide/history/restore", []string{"POST"}},
	{"/api/v1/fs/browse", []string{"GET", "HEAD"}},
	{"/api/v1/fs/stat", []string{"GET", "HEAD"}},
	{"/api/v1/fs/read", []string{"GET", "HEAD"}},
}

var contextRoutes = []authRoute{
	{"/api/v1/workspaces/:id/context", []string{"GET", "HEAD", "PUT"}},
	{"/api/v1/workspaces/:id/context/materialize", []string{"POST"}},
	{"/api/v1/workspaces/:id/context/preview", []string{"POST"}},
}
var defaultSoulRoutes = []authRoute{{"/api/v1/library/default-soul", []string{"GET", "HEAD", "PUT"}}}

var libraryRoutes = []authRoute{
	{"/api/v1/library/skills/import", []string{"POST"}},
	{"/api/v1/library/skills", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/library/skills/:name", []string{"GET", "HEAD", "PUT", "DELETE"}},
	{"/api/v1/library/skills/:name/files", []string{"GET", "HEAD"}},
	{"/api/v1/library/skills/:name/file", []string{"GET", "HEAD", "PUT", "DELETE"}},
	{"/api/v1/library/souls", []string{"GET", "HEAD"}},
	{"/api/v1/library/souls/:name", []string{"GET", "HEAD", "PUT", "DELETE"}},
	{"/api/v1/library/context", []string{"GET", "HEAD"}},
	{"/api/v1/library/context/:name", []string{"GET", "HEAD", "PUT", "DELETE"}},
	{"/api/v1/library/provider-skills", []string{"GET", "HEAD"}},
	{"/api/v1/library/provider-skills/:provider/:name", []string{"GET", "HEAD"}},
	{"/api/v1/library/provider-skills/:provider/:name/file", []string{"GET", "HEAD"}},
}
