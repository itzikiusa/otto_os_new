// Package daemon owns the independent Go daemon's bounded lifecycle and composes
// the explicitly ported feature services against its one owned state profile.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"otto/internal/config"
	"otto/internal/desktop/reservedendpoint"
	"otto/internal/improve"
	"otto/internal/state"
	"otto/internal/workflows"
)

const httpDrainCap = 3 * time.Second

// Server is single-use. New has no profile side effects; Run owns every resource
// from profile lock acquisition through state closure and listener teardown.
type Server struct {
	config        config.Config
	options       BootOptions
	handler       http.Handler
	telemetry     *telemetryRuntime
	desktopPeer   *desktopPeerRuntime
	network       *networkListener
	ready         chan struct{}
	mu            sync.RWMutex
	started       bool
	shutdown      *serverShutdown
	shutdownReady bool
	address       string
}

func New(cfg config.Config) (*Server, error) {
	return NewWithOptions(cfg, BootOptions{})
}

func NewWithOptions(cfg config.Config, options BootOptions) (*Server, error) {
	if options.Environment != nil {
		options.Environment = append([]string{}, options.Environment...)
	}
	if options.DesktopPeer != nil {
		peer := *options.DesktopPeer
		options.DesktopPeer = &peer
	}
	if options.ModelCatalog != nil {
		copied := *options.ModelCatalog
		if copied.Environment != nil {
			copied.Environment = append([]string{}, copied.Environment...)
		}
		options.ModelCatalog = &copied
	}
	options.Backup = cloneBackupAdapters(options.Backup)
	options.Browser = cloneBrowserAdapters(options.Browser)
	options.LSP = cloneLSPAdapters(options.LSP)
	kubernetes, err := cloneKubernetesAdapters(options.Kubernetes)
	if err != nil {
		return nil, err
	}
	options.Kubernetes = kubernetes
	if options.TransferSpoolBytes == 0 {
		options.TransferSpoolBytes = cfg.TransferSpoolBytes
	}
	if options.TransferSpoolBytes < 0 {
		return nil, errors.New("transfer artifact byte budget must be positive")
	}
	if options.SQLWorkerPath == "" {
		options.SQLWorkerPath = cfg.SQLWorkerPath
	}
	if options.SQLWorkerPath != "" && !filepath.IsAbs(options.SQLWorkerPath) {
		return nil, fmt.Errorf("SQL worker path must be absolute: %q", options.SQLWorkerPath)
	}
	if cfg.Host == "" {
		cfg.Host = "127.0.0.1"
	}
	ip := net.ParseIP(cfg.Host)
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("non-loopback listener %q is not supported", cfg.Host)
	}
	if err := validateOwnedListener(options.OwnedListener, cfg); err != nil {
		return nil, err
	}
	s := &Server{config: cfg, options: options, ready: make(chan struct{}), handler: newRouter()}
	return s, nil
}

// Handler remains stable across startup; composition is installed only after
// the lifecycle owns its profile. New itself never opens a database.
func (s *Server) Handler() http.Handler { return s }

func (s *Server) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	s.mu.RLock()
	handler := s.handler
	s.mu.RUnlock()
	handler.ServeHTTP(writer, request)
}

// Ready closes only after the profile and database are owned and serving begins.
// A caller waiting for startup must also observe Run's result for boot failures.
func (s *Server) Ready() <-chan struct{} { return s.ready }

// LivePort observes the actual optional TLS owner, never saved preferences.
func (s *Server) LivePort() (uint16, bool) {
	s.mu.RLock()
	owner := s.network
	s.mu.RUnlock()
	if owner == nil {
		return 0, false
	}
	return owner.LivePort()
}

func (s *Server) Address() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.address
}

func (s *Server) Run(ctx context.Context) (err error) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return errors.New("daemon server can only run once")
	}
	s.started = true
	s.mu.Unlock()
	if s.options.OwnedListener != nil {
		defer s.options.OwnedListener.Close()
	}
	if ctx.Err() != nil {
		return nil
	}
	ctx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	// Recheck actual original kernel listener before even creating a profile lock.
	if err := validateOwnedListener(s.options.OwnedListener, s.config); err != nil {
		return err
	}
	if err := validateAdoptedStartup(ctx, s.config.DataDir, s.options.AdoptionAdmission); err != nil {
		return err
	}
	// The archived source selector policy is admitted before ANY profile lock,
	// state boot, credential read or background service. Unselected startup keeps
	// its existing nil/captured environment semantics and defaults unchanged.
	selectedEnvironment := s.options.Environment
	if admission := s.options.AdoptionAdmission; admission != nil {
		base := selectedEnvironment
		if base == nil {
			base = append([]string{}, os.Environ()...)
		}
		var modeErr error
		selectedEnvironment, modeErr = admission.CredentialEnvironment(ctx, s.config.DataDir, base)
		if modeErr != nil {
			return modeErr
		}
	}
	// Copied live-state profiles are validation artifacts, not adopted daemon
	// profiles. Refuse before even creating a lock file or binding a listener.
	if err := refuseValidationOnly(s.config.DataDir); err != nil {
		return err
	}
	lock, err := acquireProfile(s.config.DataDir)
	if err != nil {
		return err
	}
	transferred := false
	defer func() {
		if !transferred {
			err = errors.Join(err, lock.Close())
		}
	}()
	// The lock's name was canonicalized after resolving directory symlinks.
	// Derive state from that same profile, rather than letting filepath.Join
	// clean a raw `symlink/../profile` into a different directory. Retain the
	// caller's config representation; only lifecycle-owned paths are resolved.
	ownedConfig := s.config
	ownedConfig.DataDir = filepath.Dir(lock.Name())
	if err := refuseValidationOnly(ownedConfig.DataDir); err != nil {
		return err
	}
	if err := validateAdoptedStartup(ctx, ownedConfig.DataDir, s.options.AdoptionAdmission); err != nil {
		return err
	}
	// Only the revalidated copied-state ticket may select the release
	// opener. Resolve that policy from the profile whose lock we hold.
	releaseState := false
	if admission := s.options.AdoptionAdmission; admission != nil {
		releaseState, err = admission.UsesReleaseState(ctx, ownedConfig.DataDir)
		if err != nil {
			return err
		}
		if releaseState {
			if s.options.OwnedListener == nil || s.options.Secrets != nil {
				return errors.New("selected release state requires its owned desktop listener and source credential store")
			}
			pending, err := state.OfflineCompactionPending(ownedConfig.DBPath())
			if err != nil {
				return err
			}
			if pending {
				return errors.New("selected release profile has an unconfirmed compaction swap")
			}
		}
	}
	// Bind before state boot: a port conflict must not migrate a database.
	listener := s.options.OwnedListener
	if listener == nil {
		listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort(s.config.Host, strconv.Itoa(int(s.config.Port))))
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("bind daemon: %w", err)
	}
	defer listener.Close()
	if admission := s.options.AdoptionAdmission; admission != nil {
		if err := admission.ValidateStartup(ctx, ownedConfig.DataDir, "http://"+listener.Addr().String()); err != nil {
			return err
		}
	}
	distributionReceipt := ManagedDistributionReceipt(lookupEnvFrom(selectedEnvironment))
	distributionProfileExisted := false
	if distributionReceipt != nil {
		distributionProfileExisted = distributionProfileExistedAt(ownedConfig.DBPath())
	}
	var store *state.Store
	if releaseState {
		// The ordinary pre-open compaction can mutate state before the
		// release ledger is admitted. The selected opener checks it read-only.
		store, err = state.OpenSelectedReleaseProfile(ctx, ownedConfig.DBPath(), workflows.CheckSelectedReleaseWorkflow)
	} else {
		store, err = openDaemonStateWithCompaction(ctx, ownedConfig.DBPath(), s.options.Logger)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("open daemon state: %w", err)
	}
	defer func() {
		if !transferred {
			err = errors.Join(err, store.Close())
		}
	}()
	if ctx.Err() != nil {
		return nil
	}
	if _, maintenanceErr := state.MaintenanceBoot(ctx, store); maintenanceErr != nil {
		logger := s.options.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("SQLite boot maintenance failed", "error", maintenanceErr)
	}
	if ctx.Err() != nil {
		return nil
	}
	// Source open-state maintenance settles interrupted improvement runs even
	// when learning supervisors are disabled. A failed sweep warns and serves.
	if _, sweepErr := improve.FailOrphanedRuns(ctx, store); sweepErr != nil {
		logger := s.options.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("orphaned improvement recovery failed", "error", sweepErr)
	}
	if distributionReceipt != nil && ctx.Err() == nil {
		if seedErr := s.runDistributionBootstrap(ctx, store, selectedEnvironment, *distributionReceipt, distributionProfileExisted); seedErr != nil {
			logger := s.options.Logger
			if logger == nil {
				logger = slog.Default()
			}
			logger.Warn("distribution seed adoption deferred; retain current selections", "error", seedErr)
		}
	}
	options := s.options
	options.Environment = selectedEnvironment
	options.shareTransport = s
	options.logDir = ownedConfig.LogDir
	options.apiOrigin = "http://" + listener.Addr().String()
	options.pluginHostAPI = options.apiOrigin + "/api/v1/plugin-host"
	app, err := newApplication(ctx, store, options)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("compose daemon services: %w", err)
	}
	shutdown := &serverShutdown{closeApplication: func() bool { return app.closeWithIngress(app.closeServices) }, closeStore: func() error { return errors.Join(app.closeState.diagnostic(), store.Close()) }, closeProfile: lock.Close}
	s.mu.Lock()
	s.shutdown = shutdown
	s.mu.Unlock()
	transferred = true
	defer func() {
		cancelRun()
		s.mu.Lock()
		s.telemetry = nil
		s.desktopPeer = nil
		s.shutdownReady = true
		s.mu.Unlock()
		err = errors.Join(err, s.drainShutdown(shutdown))
	}()
	stopMemoryDiagnostic, err := startGoMemoryDiagnostic(ctx, ownedConfig.DataDir, app.usage)
	if err != nil {
		return err
	}
	// Join the observer and any borrowed background query before app.Close.
	defer func() { err = errors.Join(err, stopMemoryDiagnostic()) }()
	if err := app.startBackground(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("activate daemon background services: %w", err)
	}
	// Root cancellation reaches websocket/terminal owners before waiting for
	// optional HTTP leases, including an unexpected primary listener failure.
	network := newNetworkListener(ownedConfig, store, app.handler, options.Logger)
	s.mu.Lock()
	s.network = network
	s.mu.Unlock()
	defer func() {
		cancelRun()
		if closeErr := network.Close(context.Background()); closeErr != nil {
			logger := options.Logger
			if logger == nil {
				logger = slog.Default()
			}
			logger.Warn("optional network listener shutdown", "error", closeErr)
		}
		s.mu.Lock()
		s.network = nil
		s.mu.Unlock()
	}()
	if err := network.Start(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	s.mu.Lock()
	s.handler = app.handler
	s.telemetry = app.telemetry
	s.desktopPeer = app.desktopPeer
	s.mu.Unlock()
	server := &http.Server{Handler: s, BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	s.mu.Lock()
	s.address = listener.Addr().String()
	s.mu.Unlock()
	close(s.ready)
	if options.StartPlugins && app.plugins != nil {
		app.background.Add(1)
		// Like source boot recovery this is best-effort, after serving begins.
		// Close cancels and joins the supervisor before the borrowed Store closes.
		go func() {
			defer app.background.Done()
			for slug, err := range app.plugins.StartEnabled(ctx) {
				logger := options.Logger
				if logger == nil {
					logger = slog.Default()
				}
				logger.Warn("plugin startup failed", "slug", slug, "error", err)
			}
		}()
	}
	select {
	case serveErr := <-served:
		if !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("serve daemon: %w", serveErr)
		}
		return nil
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), httpDrainCap)
		defer cancel()
		shutdownErr := server.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			// Stop accepting and close active sockets when the source's drain
			// budget expires. Current foundation handlers do not block on IO.
			shutdownErr = errors.Join(shutdownErr, server.Close())
		}
		serveErr := <-served
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		return errors.Join(shutdownErr, serveErr)
	}
}

func refuseValidationOnly(dataDir string) error {
	// Append without lexical cleaning so an explicit symlink/.. path keeps
	// filesystem semantics even before the profile directory is canonicalized.
	marker := "OTTO_MIGRATION_VALIDATION_ONLY"
	if dataDir != "" {
		marker = dataDir + string(os.PathSeparator) + marker
	}
	_, err := os.Lstat(marker)
	if err == nil {
		return errors.New("profile is validation-only; explicit adoption is required before daemon startup")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return errors.New("cannot verify profile adoption state; daemon startup refused")
	}
	return nil
}

// validateOwnedListener delegates actual kernel state/address checks to the SAME
// FD5 validator; no callback, saved address, duplicate or close/rebind is proof.
func validateOwnedListener(listener net.Listener, cfg config.Config) error {
	if listener == nil {
		return nil
	}
	origin := "http://" + net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port)))
	if err := reservedendpoint.ValidateListener(listener, origin); err != nil {
		return fmt.Errorf("invalid original owned daemon listener: %w", err)
	}
	return nil
}

// DesktopPeerListenerReady is listener-bound readiness, NOT authenticated peer
// admission. Parent performs real native admission only AFTER child Ready.
func (s *Server) DesktopPeerListenerReady() bool {
	s.mu.RLock()
	peer := s.desktopPeer
	s.mu.RUnlock()
	return peer != nil && peer.ListenerReady()
}
