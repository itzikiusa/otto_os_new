package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"otto/internal/access"
	"otto/internal/adoption"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/authhttp"
	"otto/internal/aws"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/config"
	"otto/internal/connectionruntime"
	"otto/internal/connectionsessions"
	"otto/internal/connectionshttp"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/dbdrivers/mongoworker"
	"otto/internal/dbdrivers/rawtransfer"
	"otto/internal/dbdrivers/redisworker"
	"otto/internal/events"
	"otto/internal/findingagents"
	"otto/internal/hostguard"
	"otto/internal/identity"
	"otto/internal/keyedlocks"
	"otto/internal/lsp"
	"otto/internal/meta"
	"otto/internal/modelcatalog"
	"otto/internal/netguard"
	"otto/internal/plugins/httpapi"
	"otto/internal/plugins/supervisor"
	"otto/internal/processidentity"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"otto/internal/secretshttp"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmcp"
	"otto/internal/sessionsrepo"
	"otto/internal/sessiontranscript"
	"otto/internal/settings"
	"otto/internal/sftpruntime"
	"otto/internal/sharemanagement"
	"otto/internal/skillreview"
	"otto/internal/sourcetemp"
	"otto/internal/spa"
	"otto/internal/sqlast"
	"otto/internal/sshplan"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"otto/internal/telemetry"
	"otto/internal/telemetrycollector"
	"otto/internal/telemetryrequest"
	"otto/internal/transcript"
	"otto/internal/vaultdocs"
	"otto/internal/websocket"
	workflowservice "otto/internal/workflows"
	"otto/internal/workspaces"
)

// BuildVersion matches the current binary's development label. Release builds
// may inject their actual version with -ldflags '-X otto/internal/daemon.BuildVersion=...'.
var BuildVersion = "rewrite development"

// BootOptions supplies real host services and deterministic test adapters.
// Repositories and policy always use the one lifecycle-owned Store; callers
// cannot replace authentication, authorization or audit with allow-all hooks.
type BootOptions struct {
	// Trusted structured provider implementation. Nil keeps the saved
	// reader available without enabling provider admission.
	SavedThreadProvider     SavedThreadProvider
	SavedThreadStarter      SavedThreadStarter
	SavedThreadFreshPackage *SavedThreadFreshCodexOptions
	SavedThreadPackage      *SavedThreadPackageOptions
	// SavedThreadTimeline opts an adopted release into verified worker
	// planning for bounded compact older pages. It has no provider transport.
	SavedThreadTimeline bool

	// Domain-minted adopted startup capability; nil keeps unmarked ordinary profiles.
	AdoptionAdmission *adoption.StartupAdmission

	// OwnedListener is a trusted original reserved HTTP socket. Run owns its
	// lifetime once entered; nil retains ordinary daemon bind behavior.
	OwnedListener net.Listener

	// Nil keeps generic embedders in-process; trusted ottod entries explicitly supply durable holders.
	SessionHolders SessionHolderFactory
	// RetireSessionsOnClose selects final disposal of this explicitly owned
	// daemon lifetime. The default keeps persistent holders across restart.
	RetireSessionsOnClose bool
	LSP                   *LSPAdapters

	// MCPToolsBinary is an explicit trusted finished ottod artifact, including
	// when the caller is the desktop. Empty leaves session injection unavailable;
	// no current-executable or PATH discovery is performed.
	MCPToolsBinary string
	// ChannelTransports is a trusted immutable host factory, never request input.
	ChannelTransports *channels.Transports
	// Environment, when provided, is captured by value. Nil captures the host
	// environment at boot composition; HOME uses the separately captured Home.
	Environment      []string
	sessionMCP       *sessionmcp.Service
	findingAgentHost findingagents.Host // trusted native-effect test seam, never request input
	Version          string
	awsNative        *aws.NativeClient // fixture-only transport injection
	// SFTPPool is a trusted host adapter; nil retains the lazy owned source pool.
	SFTPPool           *sftpruntime.Pool
	SQLWorkerPath      string
	sqlWorkerStart     sqlast.WorkerStarter // test-only seam; nil uses production otto-sql-ast subprocess
	RedisWorkerPath    string
	RedisWorkerSHA256  string
	redisWorkerStart   redisworker.Starter // test-only seam; nil uses installed otto-plugin-connectors --redis-driver
	mongoWorkerStart   mongoworker.Starter // test-only seam; nil uses attested active first-party connectors --mongo-driver
	TransferSpoolBytes int64
	// NativeFileTransfers opts the actual shared ClickHouse driver into bounded
	// Native file IO. Nil retains the default transport; advertised UI file
	// capabilities stay separate until their format/encoding matrix is verified.
	NativeFileTransfers *rawtransfer.NativeFileLimits
	NativeCLITransfers  *rawtransfer.NativeCLITransferOptions
	ToolDetector        meta.ToolDetector
	// CapabilityRunner is trusted host probe plumbing; nil uses source which probes.
	CapabilityRunner meta.Runner
	ProviderHost     meta.Host
	HostOptions      hostguard.Options
	AuthLimits       *authhttp.Limits
	Mailer           authhttp.Mailer
	ModelCatalog     *modelcatalog.Options
	Logger           *slog.Logger
	Assets           spa.AssetLoader
	UIAssetDir       string
	Home             func() (string, bool)
	NativeTelemetry  bool
	DesktopPeer      *DesktopPeerOptions
	Usage            *UsageAdapters
	// afterUsageStart observes an acquired usage owner in isolated composition tests.
	// Nil preserves asynchronous production startup; it cannot replace any owner.
	afterUsageStart func()
	Kubernetes      *KubernetesAdapters
	Backup          *BackupAdapters
	Browser         *BrowserAdapters
	Secrets         secrets.SecretStore
	ProbeExecutor   connectionruntime.Executor
	PluginsHome     string
	PluginAgents    httpapi.AgentRunner
	// Development migration profiles never auto-run copied enabled plugins.
	// Explicit opt-in restores source post-listen startup for adopted profiles.
	StartPlugins bool
	// DisableBuiltinGit disables the built-in Git HTTP runtime and switches
	// the seven decoupled host Git boundaries into typed neutral mode.
	// Default false preserves full built-in Git behavior unchanged.
	DisableBuiltinGit bool
	// DisableBuiltinAWSConsole selects neutral AWS Console admission while
	// retaining the shared AWS account, access and transfer services.
	DisableBuiltinAWSConsole bool
	// DistributionCatalog optionally overrides the attested offline
	// `otto-catalog seed-distribution` helper for deterministic tests.
	DistributionCatalog DistributionCatalogRunner
	// FirstPartyInstaller optionally overrides the attested
	// `otto-catalog install` helper for deterministic mounted HTTP tests.
	FirstPartyInstaller FirstPartyPackageInstaller
	pluginHostAPI       string
	logDir              string
	apiOrigin           string
	contextLibrary      *contextengine.Library
	contextEngine       *contextengine.Engine
	shareTransport      sharemanagement.TransportView

	// browserWorkerExec isolates executable startup in deterministic composition tests.
	browserWorkerExec browserWorkerExecutor

	// productTranscriptAttempt lets mounted fixtures verify the worker independently of cold launch latency.
	productTranscriptAttempt productTranscriptAttempt

	// k8sProjectionAttempt keeps mounted worker correctness independent of cold launch latency.
	k8sProjectionAttempt k8sProjectionAttempt
}

type application struct {
	findingAgents *findingAgentRuntime
	lsp           *lspRuntime
	localDebug    *localDebugController

	store                               *state.Store
	bootRecovered                       bool
	ctx                                 context.Context
	cancel                              context.CancelFunc
	lifecycleMu                         sync.Mutex
	closing                             bool
	startupGate                         keyedlocks.Locks[struct{}]
	startupWork                         sync.WaitGroup
	started                             bool
	handler                             http.Handler
	cache                               *auth.Cache
	grants                              *access.GrantsRepo
	closeAssets                         func()
	closeState                          applicationCloseState
	eventBus                            *events.Bus
	closeEvents                         func()
	mcpBoot                             *mcpBoot
	mcp                                 *mcpRuntime
	eventSockets                        *websocket.Events
	plugins                             *supervisor.Manager
	pluginHTTP                          http.Handler
	background                          sync.WaitGroup
	sessions                            *sessionmanager.Manager
	stopSessions                        func()
	retireSessionProcessesOnFailedClose bool
	terminal                            *websocket.Terminal
	git                                 gitHTTPService
	connections                         *connectionsessions.Runtime
	profiles                            connectionshttp.ProfileExporter
	connectionSections                  *connectionSectionsRuntime
	connectionImport                    *connectionImportRuntime
	aws                                 *awsRuntime
	sftp                                *sftpHTTPRuntime
	database                            *databaseRuntime
	databaseChanges                     *databaseChangesRuntime
	transfers                           *transferRuntime
	issues                              *issuesRuntime
	vault                               *vaultRuntime
	vaultDocs                           *vaultDocsRuntime
	backup                              *backupRuntime
	memory                              *memoryRuntime
	memoryHTTP                          *memoryHTTPRuntime
	agentPackets                        *agentPacketRuntime
	proof                               *proofRuntime
	review                              *reviewRuntime
	improve                             *improveRuntime
	improveEnabled                      bool
	brokers                             *brokersRuntime
	resourceAccess                      *accessRuntime
	canvas                              *canvasRuntime
	usage                               *usageRuntime
	telemetry                           *telemetryRuntime
	desktopPeer                         *desktopPeerRuntime
	peerStarted                         bool
	kubernetes                          *k8sRuntime
	notifications                       *notificationsRuntime
	workflows                           *workflowRuntime
	swarmRepo                           *swarmrepo.Repository
	swarm                               *swarmRuntime
	product                             *productRuntime
	productWatcher                      *productWatcherRuntime
	skills                              *skillsHTTPRuntime
	skillsReview                        *skillreview.Runtime
	skillsEval                          *skillsEvalRuntime
	projects                            *projectsRuntime
	providerUpdate                      *providerUpdateRuntime
	modelCatalog                        *modelCatalogRuntime
	share                               *shareManagementRuntime
	otpMailer                           *sharemanagement.OTPMailer
	activity                            *activityFullRuntime
	activitySummary                     *activitySummaryRuntime
	insights                            *insightsRuntime
	bundledSkills                       *bundledSkillsRuntime
	maintenance                         *maintenanceRuntime
	delivery                            *reportdelivery.Service
	automation                          *automationRuntime
	mission                             *workgraphRuntime
	runs                                *runRuntime
	channels                            *channelsRuntime
	personalAssistant                   *assistantRuntime
	apiClient                           *apiClientRuntime
	apiGRPC                             *apiClientGRPCRuntime
	apiOAuth                            *apiClientOAuthRuntime
	snips                               *snipsRuntime
	browser                             *browserRuntime
	gameRooms                           *gameRoomsRuntime
	sessionRooms                        *sessionRoomsRuntime
	designHall                          *designHallRuntime
	sites                               *sitesRuntime
	providerAccounts                    *providerAccountsRuntime
	transcripts                         *transcriptRuntime
	handover                            *handoverRuntime
	workbench                           *borrowedHTTP
	userAdministration                  *borrowedHTTP
	manualHTTP                          *borrowedHTTP
	ingress                             *applicationIngress

	missionViews        *missionViewsRuntime
	repositoryDirectory *borrowedHTTP
	workspaceSearch     *borrowedHTTP
}

// Close retires accepted ingress IO. Unproved domain shutdown retains borrowed
// dependencies, while independently owned transports and HTTP callbacks join.
func (a *application) Close() { a.closeWithIngress(a.closeServices) }

// The shared finish runs on every domain-error return (and panic), and explicitly
// precedes borrowed bus/cache/assets release on successful shutdown. A plain
// deferred request Wait would deadlock on a stream needing its own Close first.
func (a *application) closeWithIngress(closeServices func() bool) bool {
	return a.closeState.run(func() bool { return a.performCloseWithIngress(closeServices) })
}
func (a *application) performCloseWithIngress(closeServices func() bool) (proved bool) {
	if a.ingress != nil {
		a.ingress.BeginClose()
		defer a.ingress.Close()
	}
	a.lifecycleMu.Lock()
	a.closing = true
	if a.cancel != nil {
		a.cancel()
	}
	a.lifecycleMu.Unlock()
	a.startupWork.Wait()
	// A failed earlier owner retains its borrowed Manager and Store. Disposable
	// lifetimes still own their test processes, independently of that domain's
	// join: retire only those processes, retaining every shared service for retry.
	defer func() {
		if !proved && a.retireSessionProcessesOnFailedClose && a.sessions != nil {
			if _, err := a.sessions.RetireProcessesForOwnerExit(context.Background()); err != nil {
				slog.Warn("disposable owner process retirement failed; retaining application borrowers", "error", err)
			}
		}
	}()
	proved = closeServices()
	if a.ingress != nil {
		a.ingress.Close()
	}
	if !proved {
		return false
	}
	closeApplicationFoundation(a.closeEvents, a.cache, a.closeAssets)
	return true
}

// Domain ownership order is unchanged. False retains shared borrowers when a
// native/domain join cannot be proved; HTTP transport cleanup remains separate.
func (a *application) closeServices() bool { return a.closeState.closeOwners(a.applicationCloseSteps) }

// Activation follows selected-profile ownership and complete composition. Direct
// handler/validation fixtures remain inert until this explicit boot boundary.
func (a *application) startBackground(ctx context.Context) error {
	if a == nil || ctx == nil {
		return fmt.Errorf("background startup requires application and lifetime")
	}
	a.lifecycleMu.Lock()
	if a.closing || a.ctx == nil || a.ctx.Err() != nil {
		a.lifecycleMu.Unlock()
		return fmt.Errorf("application shutting down")
	}
	a.startupWork.Add(1)
	a.lifecycleMu.Unlock()
	defer a.startupWork.Done()
	startupCtx, cancel := context.WithCancel(ctx)
	cancelDone := make(chan struct{})
	stop := context.AfterFunc(a.ctx, func() { defer close(cancelDone); cancel() })
	defer func() {
		if !stop() {
			<-cancelDone
		}
		cancel()
	}()
	ctx = startupCtx
	startupGuard, err := a.startupGate.Lock(ctx, struct{}{})
	if err != nil {
		return err
	}
	defer startupGuard.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.started {
		return nil
	}
	if a == nil || a.automation == nil || a.personalAssistant == nil {
		return fmt.Errorf("background startup requires complete automation and assistant owners")
	}
	if err := a.recoverBeforeBackground(ctx); err != nil {
		return err
	}
	if a.workflows != nil {
		if err := a.workflows.service.StartOrphanSweep(); err != nil {
			return err
		}
	}
	if a.desktopPeer != nil && !a.peerStarted {
		if err := a.desktopPeer.Start(ctx); err != nil {
			return fmt.Errorf("start installed peer: %w", err)
		}
		a.peerStarted = true
	}
	if a.maintenance != nil {
		if err := a.maintenance.Start(ctx); err != nil {
			return fmt.Errorf("start maintenance: %w", err)
		}
	}
	if err := a.automation.Start(ctx); err != nil {
		return fmt.Errorf("start automation: %w", err)
	}
	if err := a.personalAssistant.Start(ctx); err != nil {
		return fmt.Errorf("start assistant: %w", err)
	}
	if a.swarm != nil {
		if err := a.swarm.Start(ctx); err != nil {
			return fmt.Errorf("start Swarm: %w", err)
		}
	}
	if a.insights != nil {
		if err := a.insights.Start(); err != nil {
			return fmt.Errorf("start Insights: %w", err)
		}
	}
	if a.runs != nil {
		if err := a.runs.Start(ctx); err != nil {
			return fmt.Errorf("start Run With Otto: %w", err)
		}
	}
	if a.improve != nil && a.improveEnabled {
		if err := a.improve.StartBackground(); err != nil {
			return fmt.Errorf("start Improve: %w", err)
		}
	}
	if a.channels != nil {
		if err := a.channels.Start(ctx); err != nil {
			return fmt.Errorf("start channels: %w", err)
		}
	}
	if a.modelCatalog != nil {
		if err := a.modelCatalog.Start(ctx); err != nil {
			return fmt.Errorf("start model catalog: %w", err)
		}
	}
	if a.productWatcher != nil {
		if err := a.productWatcher.Start(); err != nil {
			return fmt.Errorf("start Product watcher: %w", err)
		}
	}
	// Source Design boot work is owned background IO and never fails startup.
	if a.designHall != nil {
		if err := a.designHall.Start(ctx); err != nil {
			slog.Warn("design: startup import not started", "error", err)
		}
	}
	a.started = true
	return nil
}

func newApplication(ctx context.Context, store *state.Store, options BootOptions) (*application, error) {
	if options.Environment == nil {
		options.Environment = append([]string{}, os.Environ()...)
	}
	capturedTempDir := os.TempDir()
	ctx, cancelApplication := context.WithCancel(ctx)
	composed := false
	defer func() {
		if !composed {
			cancelApplication()
		}
	}()
	if options.TransferSpoolBytes == 0 {
		options.TransferSpoolBytes = config.DefaultTransferSpoolBytes
	}
	dir, err := ownedStateDirectory(ctx, store)
	if err != nil {
		return nil, err
	}
	if err := refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	var credentialControl secretshttp.ManagedStore
	if options.Secrets == nil {
		options.Secrets, credentialControl = ownedCredentialBundleFromEnvironment(dir, options.Environment)
	}
	channelTransports := options.ChannelTransports
	if channelTransports == nil {
		channelTransports = channels.NewTransports(channels.TransportOptions{})
	}
	var otpMailer *sharemanagement.OTPMailer
	if options.Mailer == nil {
		otpMailer, err = sharemanagement.NewOTPMailer(ctx, store, options.Secrets, channelTransports)
		if err != nil {
			return nil, err
		}
		options.Mailer = otpMailer
		defer func() {
			if !composed {
				otpMailer.Close()
			}
		}()
	}
	if options.Home == nil {
		home, homeErr := os.UserHomeDir()
		if homeErr != nil || home == "" {
			return nil, fmt.Errorf("resolve daemon HOME: %v", homeErr)
		}
		options.Home = func() (string, bool) { return home, true }
	}

	capturedHome, homeOK := options.Home()
	if !homeOK || capturedHome == "" {
		return nil, fmt.Errorf("daemon HOME is unavailable")
	}
	options.Home = func() (string, bool) { return capturedHome, true }
	options.contextLibrary, options.contextEngine, err = ownedContext(ctx, store, options)
	if err != nil {
		return nil, err
	}
	settingsAdapter := decodedSettings{repo: settings.New(store)}
	providers, err := meta.LoadRegistry(ctx, settingsAdapter, options.ProviderHost)
	if err != nil {
		return nil, err
	}
	cache := auth.NewCache(true)
	grantCache := access.NewGrantCache()
	cache.SetGrantInvalidator(grantCache)
	grants := access.NewGrantsRepo(store).WithCache(grantCache).WithInvalidator(cache)
	users, tokens := identity.New(store), auth.WithCache(store, cache)
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	options.Logger = logger
	hostOptions := options.HostOptions
	// Trust decisions always read the lifecycle-owned database. Other injected
	// options customize OS discovery, not the profile or settings authority.
	hostOptions.Settings = settingsAdapter
	guard := hostguard.New(hostOptions)
	auditRepo := audit.New(store)
	sink := func(ctx context.Context, input authhttp.AuditEntry) {
		entry := audit.NewAuditEntry{UserID: input.UserID, Action: input.Action, Target: input.Target, IP: input.IP}
		if input.Detail != nil {
			raw, err := json.Marshal(input.Detail)
			if err != nil {
				logger.Warn("audit insert failed (best-effort)", "action", input.Action, "error", err)
				return
			}
			detail := json.RawMessage(raw)
			entry.Detail = &detail
		}
		if _, err := auditRepo.Insert(ctx, entry); err != nil {
			logger.Warn("audit insert failed (best-effort)", "action", input.Action, "error", err)
		}
	}
	policy := authRoutePolicy{store: store, grants: grants}
	authHandler, err := authhttp.New(authhttp.Options{Users: users, Tokens: tokens, Audit: sink, ResolveClient: resolvedClient, Authorize: policy.Authorize, Mailer: options.Mailer, Limits: options.AuthLimits})
	if err != nil {
		cache.Close()
		return nil, err
	}
	detector := options.ToolDetector
	if detector == nil {
		detector = meta.NewDetector(nil, nil)
	}
	version := options.Version
	if version == "" {
		version = BuildVersion
	}
	var installedUIHost, threadsCreateMounted bool
	firstPartyPluginDir := spa.ResolveFirstPartyPluginDir(lookupEnvFrom(options.Environment), dir)
	firstPartyPluginUI := spa.NewFirstPartyPluginUI(firstPartyPluginDir)
	metadata := meta.New(meta.Dependencies{
		Users:                users,
		Settings:             settingsAdapter,
		Authenticator:        tokens,
		Providers:            providers,
		Probes:               meta.NewProbeCache(detector, time.Now),
		Version:              version,
		InstalledUIHostCheck: func() bool { return installedUIHost },
		ThreadsCreate:        func() bool { return threadsCreateMounted },
		ThreadsUIAvailable: func(context.Context) bool {
			_, ok := firstPartyPluginUI.ResolveActive("threads")
			return ok
		},
	})
	// No alternate listener is bound in this slice. In particular, never infer
	// localhost reachability merely from holding the IPv4 loopback listener.
	router := newRouter()
	metaHandler := func(c *gin.Context) {
		response, err := metadata.Meta(c.Request.Context(), c.Request.Header)
		if err != nil {
			status, body := core.AsProblem(err)
			writeJSON(c.Writer, c.Request, status, body)
			return
		}
		writeJSON(c.Writer, c.Request, http.StatusOK, response)
	}
	router.GET("/api/v1/meta", metaHandler)
	router.HEAD("/api/v1/meta", metaHandler)
	for _, route := range authRoutes {
		for _, method := range route.methods {
			router.Handle(method, route.path, gin.WrapH(authHandler))
		}
	}
	mcpBoot, err := composeMCPBoot(ctx, router, store, tokens, options)
	if err != nil {
		cache.Close()
		return nil, err
	}
	bus, sockets := mcpBoot.bus, mcpBoot.sockets
	options = mcpBoot.options
	manager, stopSessions, err := mountSessions(ctx, router, store, tokens, policy, providers, bus, options)
	if err != nil {
		mcpBoot.Close()
		cache.Close()
		return nil, err
	}
	connectionSessions, err := connectionsessions.New(ctx, store, manager, connectionsessions.Options{Terminal: func() sshplan.TerminalOptions { return connectionTerminal(options) }, Logger: options.Logger})
	if err != nil {
		stopSessions()
		mcpBoot.Close()
		cache.Close()
		return nil, err
	}
	terminal, err := mountTerminal(router, store, tokens, manager, options)
	if err != nil {
		connectionSessions.Close()
		stopSessions()
		mcpBoot.Close()
		cache.Close()
		return nil, err
	}
	roomArchiveIndex := installedRoomsArchiveIndex(firstPartyPluginUI, lookupEnvFrom(options.Environment), capturedTempDir)
	sessionRooms, err := composeSessionRooms(ctx, store, tokens, policy, guard, manager, options.Secrets, options.apiOrigin, options.MCPToolsBinary, roomArchiveIndex)
	if err != nil {
		connectionSessions.Close()
		terminal.Close()
		stopSessions()
		mcpBoot.Close()
		cache.Close()
		return nil, err
	}
	stopRuntime := func() {
		if err := sessionRooms.Close(context.Background()); err != nil {
			logger.Error("session room shutdown failed", "error", err)
		}
		connectionSessions.Close()
		terminal.Close()
		stopSessions()
	}
	// Keep the current runtime chain live: every subsequent successful
	// composition may extend it, including its borrower-retention gates.
	var compositionAssets func()
	releaseCompositionFoundation := func() { closeApplicationFoundation(mcpBoot.Close, cache, compositionAssets) }
	abortRuntimeComposition := func() { stopRuntime(); releaseCompositionFoundation() }
	memoryOwner, err := composeMemory(ctx, store, options)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	proofOwner, err := composeProof(ctx, store, tokens, policy, bus, options.Secrets, memoryOwner)
	if err != nil {
		memoryOwner.Close()
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeMemory := stopRuntime
	stopRuntime = func() {
		stopBeforeMemory()
		proofOwner.Close()
		memoryOwner.Close()
	}
	memoryHTTP, err := composeMemoryHTTP(ctx, store, tokens, policy, memoryOwner)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeMemoryHTTP := stopRuntime
	stopRuntime = func() { _ = memoryHTTP.Close(); stopBeforeMemoryHTTP() }
	brokers, err := composeBrokers(ctx, store, tokens, policy, options)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeBrokers := stopRuntime
	stopRuntime = func() { brokers.Close(); stopBeforeBrokers() }
	usageOptions := usageHostOptions{Home: capturedHome, APIOrigin: options.apiOrigin, Roots: transcriptEnvironment(options)}
	if usageOptions.Roots.Isolated {
		usageOptions.Home = transcript.IsolatedDir(dir)
	} else {
		lookup := options.ProviderHost.LookupEnv
		if lookup == nil {
			lookup = os.LookupEnv
		}
		if value, ok := lookup("GROK_HOME"); ok && value != "" {
			usageOptions.GrokHome = &value
		}
		if value, ok := lookup("ANTIGRAVITY_DATA_DIR"); ok && value != "" {
			usageOptions.AGYData = &value
		}
	}
	if adapters := options.Usage; adapters != nil {
		usageOptions.Engine = adapters.Engine
		usageOptions.WatchFactory = adapters.WatchFactory
		usageOptions.Clock = adapters.Clock
		usageOptions.SamplerFactory = adapters.SamplerFactory
	}
	if usageOptions.Engine.ReportRollup == nil {
		usageOptions.Engine.ReportRollup = installedUsageReportRollup(firstPartyPluginUI, lookupEnvFrom(options.Environment), capturedTempDir)
	}
	usage, err := composeUsage(ctx, store, tokens, policy, manager, bus, usageOptions)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeUsage := stopRuntime
	stopRuntime = func() {
		stopBeforeUsage()
		if err := usage.Close(); err != nil {
			logger.Warn("usage runtime shutdown failed", "error", err)
		}
	}
	if options.afterUsageStart != nil {
		options.afterUsageStart()
	}
	inspector, err := processidentity.NewInspector()
	var telemetryRuntime *telemetryRuntime
	if err == nil {
		mode := telemetrycollector.HostModeHeadless
		if options.NativeTelemetry {
			mode = telemetrycollector.HostModeNativePending
		}
		telemetryRuntime, err = composeTelemetry(ctx, store, tokens, policy, usage, manager, bus, telemetryHostOptions{Inspector: inspector, Mode: mode, Home: capturedHome})
	}
	if err != nil {
		if telemetryRuntime != nil {
			if closeErr := telemetryRuntime.Close(context.Background()); closeErr != nil {
				logger.Warn("partial telemetry shutdown failed", "error", closeErr)
			}
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeTelemetry := stopRuntime
	stopRuntime = func() {
		if err := telemetryRuntime.Close(context.Background()); err != nil {
			logger.Warn("telemetry runtime shutdown failed", "error", err)
		}
		stopBeforeTelemetry()
	}
	var desktopPeer *desktopPeerRuntime
	if options.DesktopPeer != nil {
		if !options.NativeTelemetry {
			err = fmt.Errorf("installed desktop peer requires native-pending telemetry")
		} else {
			desktopPeer, err = newDesktopPeerRuntime(ctx, telemetryRuntime, desktopPeerOptions{Store: store, SocketPath: options.DesktopPeer.SocketPath, TrustedExecutable: options.DesktopPeer.TrustedExecutable})
		}
		if err != nil {
			abortRuntimeComposition()
			return nil, err
		}
		stopBeforePeer := stopRuntime
		stopRuntime = func() {
			if err := desktopPeer.Close(context.Background()); err != nil {
				logger.Warn("installed peer shutdown failed", "error", err)
			}
			stopBeforePeer()
		}
	}
	features, err := mountFeatures(ctx, router, store, tokens, policy, options, connectionSessions, firstPartyPluginUI)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeSFTP := stopRuntime
	stopRuntime = func() {
		if err := features.sftp.Close(); err != nil {
			logger.Error("SFTP shutdown failed; retaining connection owners", "error", err)
			return
		}
		stopBeforeSFTP()
	}
	if features.localDebug != nil {
		stopBeforeLocalDebug := stopRuntime
		stopRuntime = func() {
			if err := features.localDebug.Close(context.Background()); err != nil {
				logger.Error("local Debug shutdown failed; retaining owners", "error", err)
				return
			}
			stopBeforeLocalDebug()
		}
	}
	workbenchOwner, err := composeWorkbench(ctx, store, tokens, policy, bus)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeWorkbench := stopRuntime
	stopRuntime = func() { workbenchOwner.Close(); stopBeforeWorkbench() }
	settingsHandler := mountDaemonSettings(router, store, tokens, policy, providers)
	adminDBHandler := mountAdminDB(router, store, tokens, policy)
	diagnosticHandler := mountDiagnostics(router, store, tokens, policy, options.logDir, capturedHome, logger)
	var capabilityHandler gin.HandlerFunc
	userAdministrationOwner, err := composeUserAdministration(ctx, store, tokens, policy)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeUserAdministration := stopRuntime
	stopRuntime = func() { userAdministrationOwner.Close(); stopBeforeUserAdministration() }

	modelOptions := modelcatalog.Options{}
	if options.ModelCatalog != nil {
		modelOptions = *options.ModelCatalog
	}
	modelOptions.Environment = append(append([]string{}, options.Environment...), "HOME="+capturedHome)
	modelCatalog, err := composeModelCatalog(ctx, store, tokens, policy, modelOptions)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	features.mount(modelCatalogRoutes, modelCatalog)
	stopBeforeModelCatalog := stopRuntime
	stopRuntime = func() { modelCatalog.Close(); stopBeforeModelCatalog() }
	providerUpdates, err := composeProviderUpdate(ctx, store, tokens, policy, manager, providers, bus)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeProviderUpdate := stopRuntime
	stopRuntime = func() { providerUpdates.Close(); stopBeforeProviderUpdate() }
	projects, err := composeProjects(ctx, store, tokens, policy, manager, bus)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeProjects := stopRuntime
	stopRuntime = func() { _ = projects.Close(); stopBeforeProjects() }
	bundledSkills, err := composeBundledSkills(ctx, store, tokens, policy, options.contextLibrary, options)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeBundled := stopRuntime
	stopRuntime = func() { _ = bundledSkills.Close(); stopBeforeBundled() }
	insightsOwner, err := composeInsights(ctx, store, tokens, policy, manager, bus, insightsHostOptions{Home: capturedHome, Library: options.contextLibrary, Providers: providers,
		ReadSavedReport:   installedInsightsStatusReader(firstPartyPluginUI, lookupEnvFrom(options.Environment), capturedTempDir),
		ReadLatestReports: installedInsightsLatestReader(firstPartyPluginUI, lookupEnvFrom(options.Environment), capturedTempDir)})
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeInsights := stopRuntime
	stopRuntime = func() { _ = insightsOwner.Close(context.Background()); stopBeforeInsights() }
	connectionSections, err := composeConnectionSections(ctx, store, features.profiles)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	features.mount(connectionSectionsRoutes, connectionSections)
	stopBeforeSections := stopRuntime
	stopRuntime = func() { connectionSections.Close(); stopBeforeSections() }
	profiles := features.profiles
	connectionImport, err := composeConnectionImport(ctx, store, profiles, capturedHome)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	features.mount(connectionImportRoutes, connectionImport)
	stopBeforeConnectionImport := stopRuntime
	stopRuntime = func() { _ = connectionImport.Close(); stopBeforeConnectionImport() }
	transcripts, err := composeTranscriptsWithArchive(ctx, store, tokens, policy, manager, bus, options, installedAgentsArchivePlanner(ctx, firstPartyPluginUI, lookupEnvFrom(options.Environment), capturedTempDir))
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeTranscripts := stopRuntime
	stopRuntime = func() { transcripts.Close(); stopBeforeTranscripts() }
	awsRuntime, err := composeAWS(ctx, store, tokens, bus, policy, manager, options, firstPartyPluginUI)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeAWS := stopRuntime
	stopRuntime = func() { awsRuntime.Close(); stopBeforeAWS() }
	databaseOptions := options
	databaseOptions.NativeCLITransfers, err = databaseNativeCLIOptions(ctx, store, usage.engine, options)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	database, err := composeDatabase(ctx, store, tokens, policy, databaseOptions)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeDatabase := stopRuntime
	stopRuntime = func() {
		if err := database.Close(); err != nil {
			logger.Warn("database runtime shutdown failed", "error", err)
		}
		stopBeforeDatabase()
	}

	databaseChanges, err := composeDatabaseChanges(ctx, store, tokens, policy, database)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeDatabaseChanges := stopRuntime
	stopRuntime = func() {
		if err := databaseChanges.Close(); err != nil {
			logger.Error("database changes shutdown failed; retaining database owners", "error", err)
			return
		}
		stopBeforeDatabaseChanges()
	}

	if err = features.nativeDB.Bind(database.db); err != nil {
		abortRuntimeComposition()
		return nil, err
	}

	orchestrator, err := composeOrchestrator(ctx, options)
	if err == nil {
		err = database.attachOrchestrator(orchestrator)
	}
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	orchestratorHTTP, err := composeOrchestratorHTTP(ctx, store, tokens, policy, manager, providers, connectionSessions, orchestrator.orchestrator, options)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeDirectOrchestrator := stopRuntime
	stopRuntime = func() { orchestratorHTTP.Close(); stopBeforeDirectOrchestrator() }
	assistant, err := composeDatabaseAssistant(ctx, store, database, manager, providers, bus, options.contextLibrary, options.apiOrigin, options)
	if err == nil {
		err = database.attachAssistant(assistant)
	}
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	transfers, err := composeTransfers(ctx, store, tokens, policy, database, awsRuntime, options, options.TransferSpoolBytes)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeTransfers := stopRuntime
	stopRuntime = func() {
		if err := transfers.Close(); err != nil {
			logger.Warn("transfer runtime shutdown failed", "error", err)
		}
		stopBeforeTransfers()
	}

	issues, err := composeIssues(ctx, store, tokens, policy, options)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeIssues := stopRuntime
	stopRuntime = func() { issues.Close(); stopBeforeIssues() }

	vault, err := composeVault(ctx, store, tokens, policy, vaultBootOptions{Home: capturedHome, LogDir: options.logDir, Logger: logger, Environment: options.Environment})
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeVault := stopRuntime
	stopRuntime = func() { vault.Close(); stopBeforeVault() }

	gitDisabled := builtinGitDisabled(options)
	backupOptions := backupHostOptions{Home: capturedHome, Version: version, Environment: options.Environment, NeutralGit: gitDisabled, InvalidateGrants: grantCache.Clear}
	if adapters := cloneBackupAdapters(options.Backup); adapters != nil {
		backupOptions.GitBinary = adapters.GitBinary
		backupOptions.Environment = adapters.Environment
	}
	backup, err := composeBackup(ctx, store, tokens, policy, providers, vault.engine, profiles, backupOptions)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeBackup := stopRuntime
	stopRuntime = func() {
		if err := backup.Close(); err != nil {
			logger.Warn("backup runtime shutdown failed", "error", err)
		}
		stopBeforeBackup()
	}

	resourceAccess, err := composeAccess(ctx, store, tokens, policy, database, manager, mcpBoot.launchers)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeAccess := stopRuntime
	stopRuntime = func() { resourceAccess.Close(); stopBeforeAccess() }

	canvas, err := composeCanvas(ctx, store, tokens, policy, manager, bus, canvasBootOptions{Home: capturedHome, Providers: providers, Assistant: assistant})
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeCanvas := stopRuntime
	stopRuntime = func() { canvas.Close(); stopBeforeCanvas() }

	k8sOptions := k8sHostOptions{Home: capturedHome, Logger: logger, projectionAttempt: options.k8sProjectionAttempt}
	if enabled, _ := lookupEnvFrom(options.Environment)(k8sDiscoveryWorkerSwitch); enabled == "1" {
		k8sOptions.DiscoveryPackages = firstPartyPluginUI
	}
	if enabled, _ := lookupEnvFrom(options.Environment)(k8sMonitorEventWorkerSwitch); enabled == "1" || builtinK8sMonitorEditionDisabled {
		k8sOptions.MonitorEventPackages = firstPartyPluginUI
	}
	kubernetesAdapters, err := cloneKubernetesAdapters(options.Kubernetes)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	if adapters := kubernetesAdapters; adapters != nil {
		k8sOptions.Environment = adapters.Environment
		k8sOptions.Executor = adapters.Executor
		k8sOptions.Locator = adapters.Locator
	}
	kubernetes, err := composeK8s(ctx, store, tokens, policy, manager, bus, options.Secrets, usage.engine, k8sOptions)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeKubernetes := stopRuntime
	stopRuntime = func() {
		if err := kubernetes.Close(); err != nil {
			logger.Warn("Kubernetes runtime shutdown failed", "error", err)
		}
		stopBeforeKubernetes()
	}
	notifications, err := composeNotifications(ctx, store, tokens, bus)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeNotifications := stopRuntime
	stopRuntime = func() {
		if err := notifications.Close(); err != nil {
			logger.Warn("notification runtime shutdown failed", "error", err)
		}
		stopBeforeNotifications()
	}
	outboundGuard := &netguard.Guard{}
	apiEnvLookup := lookupEnvFrom(options.Environment)
	apiWorkers := resolveInstalledAPIWorkers(firstPartyPluginDir, firstPartyPluginUI, apiEnvLookup, 2*time.Second)
	apiClient, err := composeAPIClient(ctx, store, tokens, policy, bus, options.Secrets, outboundGuard, apiClientExecutionOptions{ScriptWorkerPath: options.SQLWorkerPath, Matcher: database.syntax, OpenAPIExporter: apiWorkers.openAPIExporter, StepEvaluator: apiWorkers.stepEvaluator, CurlImporter: apiWorkers.curlImporter, PersistentWorker: apiWorkers.persistent, LookupEnv: apiEnvLookup})
	if err != nil {
		if apiWorkers.persistent != nil {
			_ = apiWorkers.persistent.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeAPIClient := stopRuntime
	stopRuntime = func() {
		if err := apiClient.Close(); err != nil {
			logger.Warn("API-client runtime shutdown failed", "error", err)
		}
		stopBeforeAPIClient()
	}
	apiGRPC, err := composeAPIClientGRPC(ctx, store, tokens, policy, apiClient, outboundGuard)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeGRPC := stopRuntime
	stopRuntime = func() {
		if err := apiGRPC.Close(); err != nil {
			logger.Warn("gRPC runtime shutdown failed", "error", err)
		}
		stopBeforeGRPC()
	}
	apiOAuth, err := composeAPIClientOAuth(ctx, store, tokens, policy, apiClient, options.Secrets, outboundGuard, apiClientOAuthHostOptions{APIOrigin: options.apiOrigin})
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeOAuth := stopRuntime
	stopRuntime = func() {
		if err := apiOAuth.Close(); err != nil {
			logger.Warn("OAuth runtime shutdown failed", "error", err)
		}
		stopBeforeOAuth()
	}
	snips, err := composeSnips(ctx, store, tokens, policy, options)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeSnips := stopRuntime
	stopRuntime = func() { snips.Close(); stopBeforeSnips() }
	// Capture Browser's process-discovery environment from this application,
	// retaining an explicit trusted per-Browser override when supplied.
	browserInputs := cloneBrowserAdapters(options.Browser)
	if browserInputs == nil {
		browserInputs = &BrowserAdapters{}
	}
	if browserInputs.Env == nil {
		browserInputs.Env = append([]string{}, options.Environment...)
	}
	browserOptions := browserOpts(browserInputs, capturedHome, database.syntax, outboundGuard)
	browserOptions.PlanTabPatch, browserOptions.ProjectHistory = selectedBrowserWorker(firstPartyPluginUI, dir, options.browserWorkerExec)
	browser, err := composeBrowserFull(ctx, store, tokens, policy, bus, options.Secrets, browserOptions, browserFullOptions{Manager: manager, Turns: assistant.turns, Providers: providers, Vault: vault})
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeBrowser := stopRuntime
	stopRuntime = func() {
		if err := browser.Close(); err != nil {
			logger.Warn("browser runtime shutdown failed", "error", err)
		}
		stopBeforeBrowser()
	}
	lspOwner, err := composeLSP(ctx, store, tokens, policy, bus, manager, options.Environment, capturedHome, options.logDir, logger, options.LSP)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeLSP := stopRuntime
	stopRuntime = func() {
		if err := lspOwner.Close(context.Background()); err != nil {
			logger.Warn("LSP shutdown failed", "error", err)
		}
		stopBeforeLSP()
	}
	gameRooms, err := composeGameRooms(ctx, store, tokens, policy, guard, options.apiOrigin)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeGameRooms := stopRuntime
	stopRuntime = func() {
		if err := gameRooms.Close(context.Background()); err != nil {
			logger.Warn("game rooms runtime shutdown failed", "error", err)
		}
		stopBeforeGameRooms()
	}
	designHall, err := composeDesignHall(ctx, store, tokens, policy, bus, options.Environment)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeDesignHall := stopRuntime
	stopRuntime = func() {
		if err := designHall.Close(); err != nil {
			logger.Warn("Design Hall runtime shutdown failed", "error", err)
		}
		stopBeforeDesignHall()
	}
	sites, err := composeSites(ctx, store, tokens, policy, bus, designHall)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeSites := stopRuntime
	stopRuntime = func() { sites.Close(); stopBeforeSites() }
	providerAccounts, err := composeProviderAccounts(ctx, store, tokens, policy, manager, options)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeProviderAccounts := stopRuntime
	stopRuntime = func() {
		if err := providerAccounts.Close(context.Background()); err != nil {
			logger.Warn("provider account runtime shutdown failed", "error", err)
		}
		stopBeforeProviderAccounts()
	}
	mcpOptions, err := mcpBoot.foundation.hostOptions(mcpFoundationHostOptions{Manager: manager, Artifacts: designHall.service.Store(), Home: capturedHome, BaseURL: options.apiOrigin, Version: version, Environment: options.Environment, Guard: mcpBoot.foundation.managedWrite, LegacyLaunchers: mcpBoot.launchers})
	var repositoryDirectory *borrowedHTTP
	if err == nil {
		repositoryDirectory, err = composeRepositoryDirectory(ctx, store, tokens, policy, manager, options)
	}
	if repositoryDirectory != nil {
		stopBeforeDirectory := stopRuntime
		stopRuntime = func() { repositoryDirectory.Close(); stopBeforeDirectory() }
	}
	var mcpRuntime *mcpRuntime
	if err == nil {
		mcpOptions.NeutralGit = gitDisabled
		mcpOptions.DisableInstalledMCP = mcpBoot.installedDisabled
		if !mcpOptions.DisableInstalledMCP && firstPartyPluginUI != nil {
			mcpOptions.ProjectProviderCatalog = installedMCPProviderCatalog(firstPartyPluginUI)
			mcpOptions.PrepareProviderCatalog = prepareMCPProviderCatalog(ctx, func() { firstPartyPluginUI.ResolveActive("mcp") })
		}
		mcpRuntime, err = composeMCP(ctx, store, tokens, policy, manager, bus, options.Secrets, mcpOptions)
	}
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeMCP := stopRuntime
	stopRuntime = func() { mcpRuntime.Close(); stopBeforeMCP() }
	router.NoMethod(func(c *gin.Context) {
		telemetryrequest.SelectedRoute(c.Request, originalSelectedTemplate(ginMethodTemplate(router, c)))
		if p := c.Request.URL.EscapedPath(); p == "/api/v1/admin/db/stats" || p == "/api/v1/admin/db/compact" {
			adminDBHandler(c)
			return
		}
		if diagnosticRoute(c.Request.URL.EscapedPath()) {
			diagnosticHandler(c)
			return
		}
		if capabilityRoute(c.Request.URL.EscapedPath()) {
			capabilityHandler(c)
			return
		}
		if c.Request.URL.EscapedPath() == "/api/v1/settings" {
			settingsHandler(c)
			return
		}
		if allowed := allowedMethods(c.Request.URL.EscapedPath()); allowed != "" {
			c.Header("Allow", allowed)
		}
		c.Status(http.StatusMethodNotAllowed)
		c.Writer.WriteHeaderNow()
	})
	assets, closeAssets, err := openUIAssets(options, logger)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	compositionAssets = closeAssets
	installedUIHost = firstPartyPluginUI != nil && spa.HasInstalledPluginImportMap(assets)
	fallback := spa.NewWithFirstPartyVerifier(assets, firstPartyPluginUI)
	router.NoRoute(func(c *gin.Context) { fallback.ServeHTTP(c.Writer, c.Request) })
	pluginOptions := options
	if pluginOptions.PluginAgents == nil {
		claude, err := httpapi.NewOrchestratorClaude(orchestrator.orchestrator)
		if err != nil {
			abortRuntimeComposition()
			return nil, err
		}
		pluginOptions.PluginAgents = defaultPluginAgents(claude, options.Environment, capturedTempDir)
	}
	plugins, pluginHandler, err := composePlugins(store, tokens, grants, dir, pluginOptions)
	if err != nil {
		abortRuntimeComposition()
		return nil, err
	}
	git, sharedGitStore, sharedGitOptions, executionGit, err := composeBuiltinGit(ctx, store, tokens, bus, policy, options, proofOwner, firstPartyPluginUI)
	if err != nil {
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	handoverGitStore := sharedGitStore
	if gitDisabled {
		handoverGitStore = nil
	}
	handoverGitEnricher := newDaemonHandoverGitEnricher(handoverGitStore, sharedGitOptions)
	handoverOwner, err := composeHandover(ctx, store, tokens, policy, manager, orchestrator.orchestrator, handoverGitEnricher, bus, options.Environment)
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeHandover := stopRuntime
	stopRuntime = func() { handoverOwner.Close(); stopBeforeHandover() }

	reviewOwner, err := composeReview(ctx, store, tokens, policy, manager, providers, bus, reviewHostOptions{Home: capturedHome, TempDir: capturedTempDir, Library: options.contextLibrary, Git: sharedGitStore, GitOptions: sharedGitOptions, Database: database, Proof: proofOwner, Issues: issues, Usage: usage, Secrets: options.Secrets})
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeReview := stopRuntime
	stopRuntime = func() { reviewOwner.Close(); stopBeforeReview() }

	activityOwner, err := composeActivityFull(ctx, store, tokens, policy, manager, activityFullOptions{Proof: proofOwner.service, GitStore: sharedGitStore, GitOptions: sharedGitOptions, Notifications: notifications.service, Events: bus, Environment: append([]string{}, options.Environment...)})
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	activitySummary := activityOwner.http
	stopBeforeActivity := stopRuntime
	stopRuntime = func() { _ = activityOwner.Close(); stopBeforeActivity() }

	improveOwner, err := composeImprove(ctx, store, tokens, policy, bus, reviewOwner, transcriptEnvironment(options))
	if err != nil {
		stopRuntime()
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		releaseCompositionFoundation()
		return nil, err
	}
	stopBeforeImprove := stopRuntime
	stopRuntime = func() { _ = improveOwner.Close(); stopBeforeImprove() }
	improveFlag, _ := capturedMCPLookup(options.Environment, capturedHome)("OTTO_SELF_IMPROVE")
	improveEnabled := improveFlag != "0" && improveFlag != "false" && improveFlag != "off"

	delivery, err := reportdelivery.New(ctx, reportdelivery.Options{Store: store, Secrets: options.Secrets, Transports: channelTransports})
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeDelivery := stopRuntime
	stopRuntime = func() { delivery.Close(); stopBeforeDelivery() }
	abortComposition := func() {
		stopRuntime()
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		releaseCompositionFoundation()
	}
	rawSkillEnv := options.ProviderHost.LookupEnv
	if rawSkillEnv == nil {
		captured := make(map[string]string)
		for _, entry := range options.Environment {
			if key, value, ok := strings.Cut(entry, "="); ok {
				captured[key] = value
			}
		}
		rawSkillEnv = func(key string) (string, bool) { value, ok := captured[key]; return value, ok }
	}
	var providerHome *string
	if value, present := rawSkillEnv("HOME"); present && utf8.ValidString(value) {
		providerHome = &value
	}
	skillScratch, _ := rawSkillEnv("OTTO_SKILLEVAL_DIR")
	if !utf8.ValidString(skillScratch) {
		skillScratch = ""
	}
	var rawSkillTemporary *string
	if value, present := rawSkillEnv("TMPDIR"); present {
		rawSkillTemporary = &value
	}
	skillTempRoots, err := sourcetemp.CaptureFromTMPDIR(rawSkillTemporary)
	if err != nil {
		abortComposition()
		return nil, err
	}
	plannerPaths := product.CapturePlannerPaths(rawSkillEnv, skillTempRoots.Standard)
	vaultDocsResolver, err := providerresolve.New(store, providers)
	if err != nil {
		abortComposition()
		return nil, err
	}
	vaultDocsOwner, err := composeVaultDocs(ctx, store, tokens, policy, vaultdocs.Options{Store: store, Vault: vault.engine, Turns: assistant.turns, Manager: manager, Library: options.contextLibrary, Bus: bus, Providers: providers, Resolver: vaultDocsResolver, Roles: access.NewRoleChecker(store), Trust: sessionmanager.NewTrustStore(capturedHome), Home: capturedHome, SourceHome: providerHome, TempDir: skillTempRoots.Standard, ContextRoot: filepath.Join(dir, "context"), Logger: logger})
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeVaultDocs := stopRuntime
	stopRuntime = func() { vaultDocsOwner.Close(); stopBeforeVaultDocs() }

	swarmRepository := swarmrepo.New(store)
	if err = mountFindingManual(router, store, tokens, policy, bus, issues, options.Secrets); err != nil {
		abortComposition()
		return nil, err
	}
	if err = mountE2ESeeds(router, store, tokens, policy, reviewOwner, options.Environment); err != nil {
		abortComposition()
		return nil, err
	}
	manualOwner, err := composeManualHTTP(ctx, router, tokens, policy)
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeManualHTTP := stopRuntime
	stopRuntime = func() { manualOwner.Close(); stopBeforeManualHTTP() }
	findingAgents, err := composeFindingAgents(ctx, store, tokens, policy, manager, providers, bus, sharedGitOptions, gitDisabled, options, filepath.Join(dir, "tmp"), skillTempRoots.Standard)
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeFindingAgents := stopRuntime
	stopRuntime = func() {
		if err := findingAgents.Close(); err != nil {
			logger.Error("finding agent shutdown failed; retaining owners", "error", err)
			return
		}
		stopBeforeFindingAgents()
	}
	productOwner, err := composeProduct(ctx, store, tokens, policy, bus, productHostOptions{Plugins: firstPartyPluginUI, Environment: options.Environment, Canvas: canvas.repo, Repository: productrepo.New(store), Swarm: swarmRepository, Improvement: improveOwner.engine, Issues: issues.repo, Secrets: options.Secrets, Manager: manager, Turns: assistant.turns, Library: options.contextLibrary, Providers: providers, Usage: usage, Memory: memoryOwner, Home: capturedHome, TempDir: capturedTempDir, SessionTempDir: &skillTempRoots.Standard, DataDir: dir, transcriptAttempt: options.productTranscriptAttempt})
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeProduct := stopRuntime
	stopRuntime = func() { _ = productOwner.Close(context.Background()); stopBeforeProduct() }
	productWatcher, err := composeProductWatcher(productOwner, store, bus, orchestrator.orchestrator, improveOwner.engine, sessionmanager.NewTrustStore(capturedHome), "claude")
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeProductWatcher := stopRuntime
	stopRuntime = func() { _ = productWatcher.Close(context.Background()); stopBeforeProductWatcher() }

	skillRoots := transcriptEnvironment(options)
	codexHome := ""
	if skillRoots.CodexHome != nil {
		codexHome = *skillRoots.CodexHome
	}
	skillsReview, err := composeSkillsReview(ctx, store, manager, providers, bus, skillsReviewHostOptions{Database: database, Library: options.contextLibrary, Trust: sessionmanager.NewTrustStore(capturedHome), Home: capturedHome, CodexHome: codexHome, TempDir: capturedTempDir, Roots: skillRoots})
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeSkillsReview := stopRuntime
	stopRuntime = func() { _ = skillsReview.Close(context.Background()); stopBeforeSkillsReview() }
	skillsEval, err := composeSkillsEval(ctx, store, manager, providers, bus, skillsEvalHostOptions{Database: database, Library: options.contextLibrary, Trust: sessionmanager.NewTrustStore(capturedHome), Proof: proofOwner.service, Git: sharedGitStore, GitOptions: sharedGitOptions, Home: capturedHome, TempDir: capturedTempDir, TempRoots: &skillTempRoots, ScratchDir: skillScratch, Roots: skillRoots, ProviderHome: providerHome})
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeSkillsEval := stopRuntime
	stopRuntime = func() { _ = skillsEval.Close(context.Background()); stopBeforeSkillsEval() }
	designResolver, err := providerresolve.New(store, providers)
	if err != nil {
		abortComposition()
		return nil, err
	}
	designAssist, err := composeDesignAssist(ctx, store, bus, manager, providers, designAssistHostOptions{
		Design: designHall, Runs: assistant.turns, Product: productOwner.repo,
		Improve: improveOwner.engine, Memory: memoryOwner.service,
		Roles: access.NewRoleChecker(store), Workspaces: workspaces.New(store),
		Resolver: designResolver, Trust: sessionmanager.NewTrustStore(capturedHome),
		Home: capturedHome, Temps: &skillTempRoots,
	})
	if err != nil {
		abortComposition()
		return nil, err
	}
	if err = bindDesignAssist(designHall, designAssist); err != nil {
		_ = designAssist.Close(context.Background())
		abortComposition()
		return nil, err
	}
	// This child borrows Product/Improve/Memory/Turns. Retire it before those
	// owners both during construction unwind and during normal app shutdown.
	stopBeforeDesignAssist := stopRuntime
	stopRuntime = func() { _ = designHall.Close(); stopBeforeDesignAssist() }
	skillsOwner, err := composeSkillsHTTP(ctx, store, tokens, policy, bus, skillsHTTPHostOptions{Review: skillsReview, Eval: skillsEval.runtime, Golden: skillsEval.golden, Matrices: skillsEval.matrices, Evals: skillsEval.evals})
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeSkillsHTTP := stopRuntime
	stopRuntime = func() { _ = skillsOwner.Close(context.Background()); stopBeforeSkillsHTTP() }
	wfGitStore := sharedGitStore
	var wfReviews *workflowservice.WorkflowReviewHost
	if gitDisabled {
		wfGitStore = nil
	} else if executionGit != nil {
		wfReviews = &workflowservice.WorkflowReviewHost{Runtime: reviewOwner.runtime, Git: executionGit, Budgets: usage.budgets, Home: capturedHome}
	}
	workflows, err := composeWorkflows(ctx, store, tokens, policy, manager, providers, bus, usage, workflowHostOptions{RetryReplay: installedWorkflowReplayPlanner(firstPartyPluginUI, dir), GraphOrder: installedWorkflowGraphOrder(firstPartyPluginUI, dir), Generation: orchestrator.orchestrator, Swarm: swarmRepository, Product: &workflowservice.WorkflowProductHost{Service: productOwner.service, Repository: productOwner.repo}, Delivery: delivery, Proof: proofOwner.service, Improve: improveOwner.engine, Home: capturedHome, APIOrigin: options.apiOrigin, Git: wfGitStore, GitOptions: sharedGitOptions, ExecutionGit: executionGit, NeutralGit: gitDisabled, Database: database.db, Brokers: brokers.service, Reviews: wfReviews, Channels: &workflowservice.WorkflowChannelHost{Integrations: channelsrepo.NewIntegrationsRepo(store), Secrets: options.Secrets, Transports: channelTransports}, API: apiClient.executor, Agents: &workflowservice.AgentHost{Turns: assistant.turns, Manager: manager, Providers: providers, Skills: assistant.skills, Home: capturedHome}, Context: &workflowservice.WorkflowContextHost{Issues: issues.repo, Clients: issues.clients, Secrets: options.Secrets}})
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeWorkflows := stopRuntime
	stopRuntime = func() { workflows.Close(); stopBeforeWorkflows() }
	capabilities, capabilityErr := newCapabilityService(store, providers, capabilityHostOptions{
		Environment: options.Environment, Runner: options.CapabilityRunner,
		LSP: lsp.NewRegistry(options.Environment), Version: version,
		OrphanedRunsSwept: workflows.service.OrphanedRunsSwept,
		GitDisabled:       gitDisabled,
	})
	if capabilityErr != nil {
		abortComposition()
		return nil, capabilityErr
	}
	capabilityHandler = mountCapabilities(router, capabilities, tokens, policy)
	maintenance, err := composeMaintenance(ctx, store, tokens, bus, maintenanceHostOptions{Manager: manager, Workflows: workflows.store})
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeMaintenance := stopRuntime
	stopRuntime = func() { maintenance.Close(); stopBeforeMaintenance() }
	proofRequirement, _ := capturedMCPLookup(options.Environment, capturedHome)("OTTO_PROOF_REQUIRE_GOAL_LOOP")
	paPluginRoot := spa.ResolveFirstPartyPluginDir(lookupEnvFrom(options.Environment), dir)
	paLookup := lookupEnvFrom(options.Environment)
	personalAgentsCadencePreviewer := resolveInstalledPersonalAgentsCadencePreviewer(paPluginRoot, paLookup, 2*time.Second)
	personalAgentsCadenceTickPlanner := resolveInstalledPersonalAgentsCadenceTickPlanner(paPluginRoot, paLookup, 2*time.Second)
	automationOwner, err := composeAutomation(ctx, store, tokens, policy, manager, providers, bus, automationHostOptions{Home: capturedHome, Database: database, Usage: usage, Proof: proofOwner, Notifications: notifications, Workflows: workflows, Library: options.contextLibrary, Secrets: options.Secrets, Transports: channelTransports, Delivery: delivery, RequireGoalProof: proofRequirement == "1" || strings.EqualFold(proofRequirement, "true"), CadencePreviewer: personalAgentsCadencePreviewer, CadenceTickPlanner: personalAgentsCadenceTickPlanner})
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeAutomation := stopRuntime
	stopRuntime = func() { automationOwner.Close(); stopBeforeAutomation() }
	swarmGitStore := sharedGitStore
	if gitDisabled {
		swarmGitStore = nil
	}
	swarmOwner, err := composeSwarm(ctx, store, tokens, policy, manager, providers, bus, swarmHostOptions{PlannerPaths: &plannerPaths, Repository: swarmRepository, Database: database, Automation: automationOwner, Product: productOwner, Usage: usage, Library: options.contextLibrary, Contexts: options.contextEngine, Git: swarmGitStore, NeutralGit: gitDisabled, Home: capturedHome, TempDir: capturedTempDir, LookupEnv: capturedMCPLookup(options.Environment, capturedHome), GitOptions: sharedGitOptions})
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeSwarm := stopRuntime
	stopRuntime = func() { _ = swarmOwner.Close(context.Background()); stopBeforeSwarm() }
	if err = bindProductSwarm(productOwner, swarmOwner); err != nil {
		abortComposition()
		return nil, err
	}
	shareOwner, err := composeShareManagement(ctx, store, tokens, policy, manager, bus, automationOwner, options, shareManagementHostOptions{Control: credentialControl, Transport: options.shareTransport, BaseURL: options.apiOrigin, PrimaryLANIP: sharemanagement.PrimaryLANIP})
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeShare := stopRuntime
	stopRuntime = func() { shareOwner.Close(); stopBeforeShare() }

	transcriptRoots := transcriptEnvironment(options)
	assistantTranscripts, err := sessiontranscript.New(sessiontranscript.Options{Manager: manager, Sessions: sessionsrepo.New(store), Roots: transcriptRoots})
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	paAssistantPluginRoot := spa.ResolveFirstPartyPluginDir(lookupEnvFrom(options.Environment), dir)
	paAssistantLookup := lookupEnvFrom(options.Environment)
	personalAgentsDeliveryPlanner := resolveInstalledPersonalAgentsDeliveryPlanner(paAssistantPluginRoot, paAssistantLookup, 2*time.Second)
	personalAgentsProactivePlanner := resolveInstalledPersonalAgentsProactivePlanner(paAssistantPluginRoot, paAssistantLookup, 2*time.Second)
	personalAssistant, err := composeAssistant(ctx, store, tokens, policy, manager, bus, assistantHostOptions{Home: capturedHome, BootID: processBootID, Memory: memoryOwner, Automation: automationOwner, Database: database, Policy: mcpBoot.foundation.agents, Contexts: options.contextEngine, Transcripts: assistantTranscripts, LookupEnv: capturedMCPLookup(options.Environment, capturedHome), Isolated: transcriptRoots.Isolated, DeliveryPlanner: personalAgentsDeliveryPlanner, ProactivePlanner: personalAgentsProactivePlanner})
	if err != nil {
		closeBuiltinGit(git)
		if plugins != nil {
			plugins.Close()
		}
		abortRuntimeComposition()
		return nil, err
	}
	stopBeforeAssistant := stopRuntime
	stopRuntime = func() {
		if err := personalAssistant.Close(context.Background()); err != nil {
			logger.Error("assistant shutdown failed", "error", err)
		}
		stopBeforeAssistant()
	}

	// These borrowers share the existing graph, runners and transports. On any
	// composition failure, unwind each new owner before its borrowed services.
	mission, err := composeWorkgraph(ctx, store, tokens, policy, bus, workgraphHostOptions{Transcripts: transcripts, Usage: usage, Workflows: workflows, Review: reviewOwner})
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeMission := stopRuntime
	stopRuntime = func() { mission.Close(); stopBeforeMission() }
	missionViews, err := composeMissionViews(ctx, store, tokens, policy, manager, bus, mission, usage)
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeMissionViews := stopRuntime
	stopRuntime = func() { missionViews.Close(); stopBeforeMissionViews() }
	runs, err := composeRunWithOtto(ctx, store, tokens, policy, manager, providers, bus, runHostOptions{Database: database, Proof: proofOwner, Issues: issues, Usage: usage, Review: reviewOwner, Automation: automationOwner, Graph: mission.graph, Secrets: options.Secrets, Transports: channelTransports, GitOptions: sharedGitOptions})
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeRuns := stopRuntime
	stopRuntime = func() { runs.Close(); stopBeforeRuns() }
	channelHooks := channelsHostOptions{Run: runs.runtime, Workflow: workflows.channelTrigger}
	if improveEnabled {
		channelHooks.Improver = improveOwner.engine
	}
	channelOwner, err := composeChannels(ctx, store, tokens, policy, manager, bus, automationOwner, options, channelHooks)
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeChannels := stopRuntime
	stopRuntime = func() { channelOwner.Close(); stopBeforeChannels() }
	runWebhook, err := runs.PublicHandler(channelOwner.publicBridge)
	if err != nil {
		abortComposition()
		return nil, err
	}

	// Source recovery settles old Run ownership before restoring sessions. The
	// remaining cross-engine recovery precedes explicit producer activation.
	if err := runs.Recover(ctx); err != nil {
		abortComposition()
		return nil, fmt.Errorf("run-with-otto recovery: %w", err)
	}
	if _, err := workspaces.New(store).ListAll(ctx); err != nil {
		abortComposition()
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	if _, err := mcpBoot.foundation.restoreSessions(ctx, manager); err != nil {
		logger.Warn("session recovery failed; deferred adoption remains available", "error", err)
	}

	workspaceSearch, err := composeWorkspaceSearch(ctx, store, tokens, policy, vault, memoryOwner)
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeSearch := stopRuntime
	stopRuntime = func() { workspaceSearch.Close(); stopBeforeSearch() }
	agentPackets, err := composeAgentPackets(ctx, store, tokens, policy, manager)
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeAgentPackets := stopRuntime
	stopRuntime = func() { agentPackets.Close(); stopBeforeAgentPackets() }
	firstPartyCatalog, err := composeFirstPartyCatalog(ctx, store, tokens, dir, options, logger)
	if err != nil {
		abortComposition()
		return nil, err
	}
	stopBeforeFirstPartyCatalog := stopRuntime
	stopRuntime = func() { firstPartyCatalog.Close(); stopBeforeFirstPartyCatalog() }
	threadProvider := options.SavedThreadProvider
	if options.SavedThreadPackage != nil && store.IsExistingRelease() {
		if threadProvider != nil {
			abortComposition()
			return nil, errors.New("configure one saved Thread provider adapter")
		}
		threadProvider, err = newPackageSavedThreadProvider(ctx, firstPartyPluginUI, *options.SavedThreadPackage)
		if err != nil {
			abortComposition()
			return nil, err
		}
	}
	threadStarter := options.SavedThreadStarter
	if options.SavedThreadFreshPackage != nil {
		if threadProvider != nil || threadStarter != nil || options.SavedThreadPackage != nil {
			abortComposition()
			return nil, errors.New("configure one fresh Thread package adapter")
		}
		threadProvider, threadStarter, err = newFreshSavedThreadPackage(ctx, firstPartyPluginUI, *options.SavedThreadFreshPackage)
		if err != nil {
			abortComposition()
			return nil, err
		}
	}
	threadMount := savedThreadMountOptions{queueBus: bus}
	if options.SavedThreadTimeline && firstPartyPluginUI != nil && store.IsExistingRelease() {
		threadMount.timeline = selectedSavedThreadTimeline(firstPartyPluginUI, capturedTempDir)
	}
	freshThreadCreate := false
	if threadStarter != nil {
		storage, storageErr := store.HasStructuredThreadStorage(ctx)
		if storageErr != nil || !storage || store.IsExistingRelease() || threadProvider == nil {
			abortComposition()
			return nil, errors.New("fresh Thread create requires rewrite storage and a trusted continuation adapter")
		}
		freshThreadCreate = true
		threadMount.starter = threadStarter
		threadMount.checkFreshCWD = manager.CheckConfinedAgentCWD
	}
	if threadProvider != nil && (store.IsExistingRelease() || freshThreadCreate) {
		continuation := newSavedThreadExecutor(ctx, store, threadProvider, bus)
		threadMount.continuation = continuation
		stopBeforeThreads := stopRuntime
		stopRuntime = func() { continuation.close(); stopBeforeThreads() }
	}
	threadsCreateMounted = mountSavedClosedThreads(router, store, tokens, grants, threadMount)
	features.mount([]authRoute{
		{threadFlowPresetsPath, []string{"GET", "HEAD", "POST"}},
		{threadFlowPresetsPath + "/:id", []string{"PUT", "DELETE"}},
	}, newThreadFlowPresets(store, policy, tokens))
	features.mount([]authRoute{
		{threadFlowHistoryPath, []string{"GET", "HEAD"}},
		{threadFlowRunPath, []string{"GET", "HEAD"}},
	}, newThreadFlowRunReads(store, grants, tokens))
	closeJenkinsReads := mountJenkinsSavedReads(ctx, router, store, tokens, grants, options, firstPartyPluginUI, capturedTempDir)
	stopBeforeJenkinsReads := stopRuntime
	stopRuntime = func() { closeJenkinsReads(); stopBeforeJenkinsReads() }

	handler := dispatchPlugins(router, pluginHandler)
	handler = dispatchFirstPartyCatalog(handler, firstPartyCatalog)
	handler = dispatchAgentPackets(handler, agentPackets)
	handler = dispatchGit(handler, git, gitDisabled)
	handler, closeInstalledGit := dispatchInstalledGitReads(ctx, handler, store, tokens, policy, firstPartyPluginUI)
	if closeInstalledGit != nil {
		stopBeforeInstalledGit := stopRuntime
		stopRuntime = func() {
			closeInstalledGit()
			stopBeforeInstalledGit()
		}
	}
	handler = dispatchReview(handler, reviewOwner)
	handler = dispatchImprove(handler, improveOwner)
	handler = dispatchMemoryHTTP(handler, memoryHTTP)
	handler = dispatchWorkbench(handler, workbenchOwner)
	handler = dispatchManualHTTP(handler, manualOwner)
	handler = dispatchFindingAgents(handler, findingAgents)
	handler = dispatchUserAdministration(handler, userAdministrationOwner)
	handler = dispatchProof(handler, proofOwner)
	handler = dispatchBrokers(handler, brokers)
	handler = dispatchHandover(handler, handoverOwner)
	handler = dispatchTranscripts(handler, transcripts)
	handler = dispatchAWS(handler, awsRuntime)
	handler = dispatchSFTP(handler, features.sftp)
	handler = dispatchDatabase(handler, database)
	handler = dispatchDatabaseChanges(handler, databaseChanges)
	handler = dispatchTransfers(handler, transfers)
	handler = dispatchIssues(handler, issues)
	handler = dispatchVault(handler, vault)
	handler = dispatchVaultDocs(handler, vaultDocsOwner)
	handler = dispatchBackup(handler, backup)
	handler = dispatchAccess(handler, resourceAccess)
	handler = dispatchCanvas(handler, canvas)
	handler = dispatchUsage(handler, usage)
	handler = dispatchTelemetry(handler, telemetryRuntime)
	handler = dispatchK8s(handler, kubernetes)
	handler = dispatchNotifications(handler, notifications)
	handler = dispatchAssistant(handler, personalAssistant)
	handler = dispatchAutomation(handler, automationOwner)
	handler = dispatchProduct(handler, productOwner)
	handler = dispatchProjects(handler, projects)
	handler = dispatchProviderUpdate(handler, providerUpdates)
	handler = dispatchOrchestrator(handler, orchestratorHTTP)
	handler = dispatchWorkflows(handler, workflows)
	handler = dispatchSwarm(handler, swarmOwner)
	handler = dispatchWorkgraph(handler, mission)
	handler = dispatchMissionViews(handler, missionViews)
	handler = dispatchRunWithOtto(handler, runs)
	handler = dispatchChannels(handler, channelOwner)
	protectedAndChannels := handler
	handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if matchedRoute(r.URL.EscapedPath(), "/api/v1/webhooks/:wid/run") {
			runWebhook.ServeHTTP(w, r)
			return
		}
		protectedAndChannels.ServeHTTP(w, r)
	})
	handler = dispatchAPIClient(handler, apiClient)
	handler = dispatchAPIClientGRPC(handler, apiGRPC)
	handler = dispatchAPIClientOAuth(handler, apiOAuth)
	handler = dispatchSnips(handler, snips)
	handler = dispatchBrowser(handler, browser)
	handler = dispatchLSP(handler, lspOwner)
	handler = dispatchSessionRooms(handler, sessionRooms)
	handler = dispatchGameRooms(handler, gameRooms)
	handler = dispatchDesignHall(handler, designHall)
	handler = dispatchSites(handler, sites)
	handler = dispatchShareManagement(handler, shareOwner)
	handler = dispatchActivityFull(handler, activityOwner)
	handler = dispatchBundledSkills(handler, bundledSkills)
	handler = dispatchSkillsHTTP(handler, skillsOwner)
	handler = dispatchInsights(handler, insightsOwner)
	handler = dispatchProviderAccounts(handler, providerAccounts)
	handler = dispatchMCP(handler, mcpRuntime)
	handler = dispatchRepositoryDirectory(handler, repositoryDirectory)
	handler = dispatchWorkspaceSearch(handler, workspaceSearch)
	handler = notifyAccessChanges(handler, bus)
	// These are transport-only Close contracts. In particular, do not close the
	// whole MCP boot owner here: its bus/session credentials follow manager join.
	transports := []func(){sockets.Close, terminal.Close}
	if apiClient != nil && apiClient.stream != nil {
		transports = append(transports, apiClient.stream.Close)
	}
	if sessionRooms != nil && sessionRooms.server != nil {
		transports = append(transports, func() { _ = sessionRooms.server.Close(context.Background()) })
	}
	if gameRooms != nil && gameRooms.server != nil {
		transports = append(transports, func() { _ = gameRooms.server.Close(context.Background()) })
	}
	handler = telemetryrequest.Wrap(handler, func() telemetry.SpanSink {
		if telemetryRuntime == nil {
			return nil
		}
		return telemetryRuntime.service
	})
	ingress, err := newApplicationIngress(ctx, suppressHeadBodies(guard.CORS(guard.Middleware(handler))), transports...)
	if err != nil {
		abortComposition()
		return nil, err
	}
	composed = true
	return &application{
		store: store, ctx: ctx, cancel: cancelApplication,
		findingAgents: findingAgents,
		lsp:           lspOwner,
		localDebug:    features.localDebug,
		handler:       ingress, ingress: ingress,
		cache: cache, grants: grants, closeAssets: closeAssets,
		handover: handoverOwner, workbench: workbenchOwner, manualHTTP: manualOwner, userAdministration: userAdministrationOwner, missionViews: missionViews, repositoryDirectory: repositoryDirectory, workspaceSearch: workspaceSearch,
		eventBus: bus, eventSockets: sockets, closeEvents: mcpBoot.Close, mcpBoot: mcpBoot, mcp: mcpRuntime, plugins: plugins, pluginHTTP: pluginHandler,
		sessions: manager, stopSessions: stopRuntime, terminal: terminal,
		retireSessionProcessesOnFailedClose: options.RetireSessionsOnClose,
		git:                                 git, connections: connectionSessions, profiles: profiles, sftp: features.sftp, connectionSections: connectionSections, connectionImport: connectionImport, transcripts: transcripts,
		aws: awsRuntime, database: database, databaseChanges: databaseChanges, transfers: transfers,
		issues: issues, vault: vault, vaultDocs: vaultDocsOwner, backup: backup, memory: memoryOwner, memoryHTTP: memoryHTTP, proof: proofOwner, review: reviewOwner, improve: improveOwner, improveEnabled: improveEnabled, brokers: brokers, resourceAccess: resourceAccess,
		canvas: canvas, usage: usage, telemetry: telemetryRuntime, desktopPeer: desktopPeer, kubernetes: kubernetes,
		modelCatalog: modelCatalog, share: shareOwner, otpMailer: otpMailer, activity: activityOwner, activitySummary: activitySummary, insights: insightsOwner, bundledSkills: bundledSkills, maintenance: maintenance, delivery: delivery, notifications: notifications, mission: mission, runs: runs, channels: channelOwner, workflows: workflows, swarmRepo: swarmRepository, swarm: swarmOwner, agentPackets: agentPackets, product: productOwner, productWatcher: productWatcher, skills: skillsOwner, skillsReview: skillsReview, skillsEval: skillsEval, projects: projects, providerUpdate: providerUpdates, automation: automationOwner, personalAssistant: personalAssistant, apiClient: apiClient, apiGRPC: apiGRPC, apiOAuth: apiOAuth, snips: snips, browser: browser, gameRooms: gameRooms, sessionRooms: sessionRooms, designHall: designHall, sites: sites, providerAccounts: providerAccounts,
	}, nil
}

func resolvedClient(request *http.Request) authhttp.ClientIdentity {
	if stamp, ok := hostguard.ClientIPFromContext(request.Context()); ok {
		return authhttp.ClientIdentity{IP: stamp.IP, Local: stamp.Local}
	}
	// A direct invocation without the outer guard cannot turn a loopback peer
	// into a trusted desktop/tunnel request. Socket IP remains useful for limits.
	peer, err := netip.ParseAddrPort(request.RemoteAddr)
	if err != nil {
		return authhttp.ClientIdentity{}
	}
	return authhttp.ClientIdentity{IP: peer.Addr()}
}

type decodedSettings struct{ repo *settings.SettingsRepo }

func (s decodedSettings) GetSetting(ctx context.Context, key string) (any, bool, error) {
	raw, err := s.repo.Get(ctx, key)
	if err != nil {
		return nil, false, err
	}
	if raw == nil {
		return nil, false, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, true, core.Error{Kind: core.Internal, Detail: "bad json column: " + err.Error()}
	}
	return value, true, nil
}
func (s decodedSettings) Get(ctx context.Context, key string) (any, error) {
	value, _, err := s.GetSetting(ctx, key)
	return value, err
}

func writeJSON(writer http.ResponseWriter, request *http.Request, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		WriteProblem(writer, core.Error{Kind: core.Internal, Detail: "encode response: " + err.Error()})
		return
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
	writer.WriteHeader(status)
	if request.Method != http.MethodHead {
		_, _ = writer.Write(body)
	}
}

type authRoute struct {
	path    string
	methods []string
}

var authRoutes = []authRoute{
	{"/api/v1/onboarding/root", []string{"POST"}},
	{"/api/v1/auth/login", []string{"POST"}},
	{"/api/v1/auth/logout", []string{"POST"}},
	{"/api/v1/auth/me", []string{"GET", "HEAD"}},
	{"/api/v1/auth/tokens", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/auth/tokens/:id", []string{"DELETE"}},
	{"/api/v1/users", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/users/:id", []string{"PATCH", "DELETE"}},
	{"/api/v1/share/verify", []string{"POST"}},
	{"/api/v1/share/extend", []string{"POST"}},
	{"/api/v1/share/whoami", []string{"GET", "HEAD"}},
}
