package browserlive

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"otto/internal/transcript"
	"strings"
	"sync"
	"time"
)

const RuntimeSweepEvery = 20 * time.Second

type BuildStatus struct {
	Build         ChromeBuild   `json:"build"`
	Version       string        `json:"version"`
	Platform      string        `json:"platform"`
	Installed     bool          `json:"installed"`
	DownloadBytes uint64        `json:"download_bytes"`
	Label         string        `json:"label"`
	SHA256Pinned  bool          `json:"sha256_pinned"`
	Path          *string       `json:"path"`
	Source        *BinarySource `json:"source"`
}
type LiveStatus struct {
	PlatformSupported bool          `json:"platform_supported"`
	Builds            []BuildStatus `json:"builds"`
	Settings          LiveSettings  `json:"settings"`
	Install           *InstallJob   `json:"install"`
	Processes         int           `json:"processes"`
	Sessions          int           `json:"sessions"`
}
type RuntimeOptions struct {
	DataDir  string
	Hooks    LiveHooks
	Settings LiveSettings
	// Catalog is the host's verified, version-pinned release catalog. No fallback
	// to the old source version or unverifiable archive metadata is synthesized.
	Catalog        []Pin
	Platform       func() string
	LookupEnv      func(string) (string, bool)
	Fetcher        Fetcher
	Extractor      Extractor
	ProcessOptions ProcessOptions
	SessionOptions SessionOptions
	StartProcess   func(context.Context, ProcessKey, LaunchSpec, DownloadPolicy, string, ProcessOptions) (*ChromeProcess, error)
	StartProxy     func(context.Context) (*GuardProxy, error)
	CreateSession  func(context.Context, *ChromeProcess, OpenParams, string, LiveHooks, SessionOptions) (*LiveSession, error)
	Now            func() time.Time
	SweepEvery     time.Duration
}
type LiveRuntime struct {
	opts               RuntimeOptions
	settingsMu         sync.RWMutex
	settings           LiveSettings
	sessionsMu         sync.Mutex
	sessions           map[string]*LiveSession
	processMu          sync.Mutex
	processes          map[ProcessKey]*ChromeProcess
	retiredMu          sync.Mutex
	retired            map[*ChromeProcess]struct{}
	retiredSessions    map[*LiveSession]struct{}
	failedCleanups     map[uint64]ProcessCleanupOwner
	nextFailedCleanup  uint64
	openAdmission      chan struct{}
	proxyMu            sync.Mutex
	proxy              *GuardProxy
	installMu          sync.Mutex
	install            *InstallJob
	installing         bool
	lifeMu             sync.Mutex
	closing            bool
	janitor            bool
	ctx                context.Context
	cancel             context.CancelFunc
	background         sync.WaitGroup
	shutdownMu         sync.Mutex
	backgroundJoinOnce sync.Once
	backgroundJoined   chan struct{}
}

func NewLiveRuntime(options RuntimeOptions) *LiveRuntime {
	if options.Hooks == nil {
		options.Hooks = NoopHooks{}
	}
	if options.Settings.Build == "" {
		options.Settings = DefaultLiveSettings()
	}
	if options.Platform == nil {
		options.Platform = CurrentPlatform
	}
	if options.LookupEnv == nil {
		options.LookupEnv = os.LookupEnv
	}
	if options.Fetcher == nil {
		options.Fetcher = NewHTTPFetcher()
	}
	if options.Extractor == nil {
		options.Extractor = DittoExtractor{}
	}
	if options.StartProcess == nil {
		options.StartProcess = StartChromeProcess
	}
	if options.CreateSession == nil {
		options.CreateSession = CreateLiveSession
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.SweepEvery <= 0 {
		options.SweepEvery = RuntimeSweepEvery
	}
	if options.Catalog == nil {
		options.Catalog = VerifiedStablePins()
	}
	options.Catalog = append([]Pin(nil), options.Catalog...)
	ctx, cancel := context.WithCancel(context.Background())
	runtime := &LiveRuntime{opts: options, settings: options.Settings, sessions: make(map[string]*LiveSession), processes: make(map[ProcessKey]*ChromeProcess), retired: make(map[*ChromeProcess]struct{}), retiredSessions: make(map[*LiveSession]struct{}), failedCleanups: make(map[uint64]ProcessCleanupOwner), backgroundJoined: make(chan struct{}), openAdmission: make(chan struct{}, 1), ctx: ctx, cancel: cancel}
	runtime.openAdmission <- struct{}{}
	if runtime.opts.StartProxy == nil {
		runtime.opts.StartProxy = func(ctx context.Context) (*GuardProxy, error) {
			return StartGuardProxy(ctx, runtime.opts.SessionOptions.Guard)
		}
	}
	return runtime
}
func (r *LiveRuntime) DataDir() string { return r.opts.DataDir }
func (r *LiveRuntime) Settings() LiveSettings {
	r.settingsMu.RLock()
	defer r.settingsMu.RUnlock()
	return r.settings
}
func (r *LiveRuntime) SetSettings(settings LiveSettings) {
	r.settingsMu.Lock()
	r.settings = settings
	r.settingsMu.Unlock()
}
func (r *LiveRuntime) pin(build ChromeBuild, platform string) *Pin {
	for _, pin := range r.opts.Catalog {
		if pin.Build == build && pin.Platform == platform {
			copy := pin
			return &copy
		}
	}
	return nil
}
func (r *LiveRuntime) resolve(build ChromeBuild) (*string, BinarySource) {
	if value, exists := r.opts.LookupEnv(ChromeBinaryEnvironment); exists {
		value = strings.TrimSpace(value)
		if value != "" {
			if ordinaryFile(value) {
				return &value, BinaryEnvironment
			}
			return nil, ""
		}
	}
	platform := r.opts.Platform()
	if platform == "" {
		return nil, ""
	}
	pin := r.pin(build, platform)
	if pin == nil {
		return nil, ""
	}
	return ResolveBinaryWith(r.opts.DataDir, *pin, nil)
}
func cloneRuntimeInstall(job *InstallJob) *InstallJob {
	if job == nil {
		return nil
	}
	copy := *job
	if job.TotalBytes != nil {
		v := *job.TotalBytes
		copy.TotalBytes = &v
	}
	if job.Error != nil {
		v := *job.Error
		copy.Error = &v
	}
	if job.FinishedAt != nil {
		v := *job.FinishedAt
		copy.FinishedAt = &v
	}
	return &copy
}
func (r *LiveRuntime) Status() LiveStatus {
	r.pruneRetiredSessions()
	platform := r.opts.Platform()
	catalogPlatform := platform
	if catalogPlatform == "" {
		catalogPlatform = "mac-arm64"
	}
	builds := make([]BuildStatus, 0, 2)
	for _, build := range []ChromeBuild{Chrome, ChromeHeadlessShell} {
		pin := r.pin(build, catalogPlatform)
		if pin == nil {
			continue
		}
		var path *string
		var source BinarySource
		if platform != "" {
			path, source = r.resolve(build)
		}
		override, _ := r.opts.LookupEnv(SHA256Environment(build))
		status := BuildStatus{Build: build, Version: pin.Version, Platform: pin.Platform, Installed: path != nil, DownloadBytes: pin.Size, Label: pin.Label, SHA256Pinned: EffectiveSHA256(*pin, override) != nil, Path: path}
		if path != nil {
			status.Source = &source
		}
		builds = append(builds, status)
	}
	r.processMu.Lock()
	processes := 0
	for _, process := range r.processes {
		if !process.IsDead() {
			processes++
		}
	}
	r.processMu.Unlock()
	r.installMu.Lock()
	install := cloneRuntimeInstall(r.install)
	r.installMu.Unlock()
	return LiveStatus{PlatformSupported: platform != "", Builds: builds, Settings: r.Settings(), Install: install, Processes: processes, Sessions: r.liveSessionCount()}
}
func (r *LiveRuntime) StartInstall(build ChromeBuild) (InstallJob, error) {
	platform := r.opts.Platform()
	if platform == "" {
		return InstallJob{}, &LiveError{Kind: LiveUnsupported}
	}
	pin := r.pin(build, platform)
	if pin == nil {
		return InstallJob{}, &LiveError{Kind: LiveUnsupported}
	}
	if IsInstalled(r.opts.DataDir, *pin) {
		job := NewInstallJob(*pin, r.opts.Now())
		job.State = InstallInstalled
		job.ReceivedBytes = pin.Size
		done := job.StartedAt
		job.FinishedAt = &done
		return job, nil
	}
	override, _ := r.opts.LookupEnv(SHA256Environment(build))
	sha := EffectiveSHA256(*pin, override)
	if sha == nil {
		return InstallJob{}, &LiveError{Kind: LiveInvalid, Message: fmt.Sprintf("the %s download's sha256 is not pinned in this Otto build — refusing to install it", build)}
	}
	r.lifeMu.Lock()
	defer r.lifeMu.Unlock()
	if r.closing {
		return InstallJob{}, &LiveError{Kind: LiveConflict, Message: "browser runtime is shutting down"}
	}
	r.installMu.Lock()
	if r.installing {
		r.installMu.Unlock()
		return InstallJob{}, &LiveError{Kind: LiveConflict, Message: "an engine download is already running"}
	}
	job := NewInstallJob(*pin, r.opts.Now())
	r.installing = true
	r.install = cloneRuntimeInstall(&job)
	r.installMu.Unlock()
	r.background.Add(1)
	go func() {
		defer r.background.Done()
		defer func() { r.installMu.Lock(); r.installing = false; r.installMu.Unlock() }()
		_, _ = Install(r.ctx, r.opts.DataDir, *pin, *sha, r.opts.Fetcher, r.opts.Extractor, func(progress InstallJob) {
			r.installMu.Lock()
			r.install = cloneRuntimeInstall(&progress)
			r.installMu.Unlock()
			r.opts.Hooks.InstallProgress(*cloneRuntimeInstall(&progress))
		})
	}()
	return job, nil
}
func (r *LiveRuntime) Session(tabID string) *LiveSession {
	r.sessionsMu.Lock()
	defer r.sessionsMu.Unlock()
	return r.sessions[tabID]
}
func (r *LiveRuntime) SessionsIn(workspaceID string) []*LiveSession {
	r.sessionsMu.Lock()
	defer r.sessionsMu.Unlock()
	sessions := make([]*LiveSession, 0)
	for _, session := range r.sessions {
		if session.WorkspaceID == workspaceID {
			sessions = append(sessions, session)
		}
	}
	return sessions
}
func (r *LiveRuntime) liveSessionCount() int {
	r.sessionsMu.Lock()
	defer r.sessionsMu.Unlock()
	count := 0
	for _, session := range r.sessions {
		if session.IsLive() {
			count++
		}
	}
	return count
}
func (r *LiveRuntime) acquireOpen(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.openAdmission:
		return nil
	}
}
func (r *LiveRuntime) releaseOpen() { r.openAdmission <- struct{}{} }
func (r *LiveRuntime) Open(ctx context.Context, params OpenParams) (*LiveSession, bool, error) {
	r.ensureJanitor()
	if !ValidProfileName(params.Profile) {
		return nil, false, &LiveError{Kind: LiveInvalid, Message: `profile must be "ephemeral" or match [a-z0-9_-]{1,40}`}
	}
	operation, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer cancel()
	defer stop()
	if e := r.acquireOpen(operation); e != nil {
		return nil, false, e
	}
	defer r.releaseOpen()
	if e := operation.Err(); e != nil {
		return nil, false, e
	}
	if existing := r.Session(params.TabID); existing != nil {
		if existing.IsLive() {
			if existing.OwnerID != params.OwnerID {
				return nil, false, &LiveError{Kind: LiveConflict, Message: "another user owns this tab's live session"}
			}
			if params.URL != nil {
				if e := existing.Navigate(operation, NavGoto, params.URL); e != nil {
					return nil, false, e
				}
			}
			return existing, false, nil
		}
		r.remove(params.TabID)
		r.retireSession(operation, existing, "replaced")
	}
	settings := r.Settings()
	if r.liveSessionCount() >= int(settings.MaxSessions) {
		return nil, false, &LiveError{Kind: LiveTooMany, Limit: settings.MaxSessions}
	}
	binary, _ := r.resolve(settings.Build)
	if binary == nil {
		if r.opts.Platform() == "" {
			return nil, false, &LiveError{Kind: LiveUnsupported}
		}
		return nil, false, &LiveError{Kind: LiveNotInstalled}
	}
	key := ProcessKeyForProfile(params.WorkspaceID, params.OwnerID, params.Profile)
	process, e := r.processFor(operation, key, *binary, settings)
	if e != nil {
		return nil, false, e
	}
	r.ensureJanitor()
	session, e := r.opts.CreateSession(operation, process, params, r.opts.DataDir, r.opts.Hooks, r.opts.SessionOptions)
	if e != nil {
		return nil, false, e
	}
	r.sessionsMu.Lock()
	r.sessions[session.TabID] = session
	r.sessionsMu.Unlock()
	r.ensureJanitor()
	r.audit(operation, "browser.live.open", session, map[string]any{"build": string(settings.Build), "headed": settings.Headed})
	return session, true, nil
}
func removeRuntimeIfSame[T any](entries map[string]*T, key string, expected *T) *T {
	if current := entries[key]; current == expected && current != nil {
		delete(entries, key)
		return current
	}
	return nil
}
func (r *LiveRuntime) remove(tabID string) *LiveSession {
	r.sessionsMu.Lock()
	defer r.sessionsMu.Unlock()
	session := r.sessions[tabID]
	delete(r.sessions, tabID)
	return session
}
func (r *LiveRuntime) Close(ctx context.Context, tabID, reason string) bool {
	session := r.remove(tabID)
	if session == nil {
		return false
	}
	r.retireSession(ctx, session, reason)
	r.audit(ctx, "browser.live.close", session, map[string]any{"reason": reason})
	return true
}
func (r *LiveRuntime) closeSnapshot(ctx context.Context, tabID string, expected *LiveSession, reason string) {
	r.sessionsMu.Lock()
	session := removeRuntimeIfSame(r.sessions, tabID, expected)
	r.sessionsMu.Unlock()
	if session != nil {
		r.retireSession(ctx, session, reason)
		r.audit(ctx, "browser.live.close", session, map[string]any{"reason": reason})
	}
}
func (r *LiveRuntime) retireSession(ctx context.Context, session *LiveSession, reason string) {
	r.retiredMu.Lock()
	r.retiredSessions[session] = struct{}{}
	r.retiredMu.Unlock()
	session.Close(ctx, reason)
	select {
	case <-session.CloseDone():
		r.retiredMu.Lock()
		delete(r.retiredSessions, session)
		r.retiredMu.Unlock()
	default:
	}
}
func (r *LiveRuntime) pruneRetiredSessions() {
	r.retiredMu.Lock()
	defer r.retiredMu.Unlock()
	for id, owner := range r.failedCleanups {
		select {
		case <-owner.CleanupDone():
			delete(r.failedCleanups, id)
		default:
		}
	}
	for session := range r.retiredSessions {
		select {
		case <-session.CloseDone():
			delete(r.retiredSessions, session)
		default:
		}
	}
}
func (r *LiveRuntime) retainFailedProcessCleanup(err error) {
	var owner ProcessCleanupOwner
	if !errors.As(err, &owner) {
		return
	}
	select {
	case <-owner.CleanupDone():
		return
	default:
	}
	r.retiredMu.Lock()
	r.nextFailedCleanup++
	r.failedCleanups[r.nextFailedCleanup] = owner
	r.retiredMu.Unlock()
}

func (r *LiveRuntime) audit(ctx context.Context, action string, session *LiveSession, detail map[string]any) {
	detail["workspace_id"] = session.WorkspaceID
	detail["profile"] = session.Profile
	owner := session.OwnerID
	r.opts.Hooks.Audit(ctx, LiveAudit{Action: action, UserID: &owner, Target: session.TabID, Detail: detail})
}
func (r *LiveRuntime) getProxy(ctx context.Context) (*GuardProxy, error) {
	r.proxyMu.Lock()
	defer r.proxyMu.Unlock()
	if r.proxy != nil {
		return r.proxy, nil
	}
	proxy, e := r.opts.StartProxy(r.ctx)
	if e != nil {
		return nil, &LiveError{Kind: LiveEngine, Message: "start the guard proxy: " + e.Error(), Cause: e}
	}
	r.proxy = proxy
	return proxy, nil
}
func (r *LiveRuntime) retireProcess(ctx context.Context, process *ChromeProcess) error {
	r.retiredMu.Lock()
	r.retired[process] = struct{}{}
	r.retiredMu.Unlock()
	if e := process.Shutdown(ctx); e != nil {
		return e
	}
	r.retiredMu.Lock()
	delete(r.retired, process)
	r.retiredMu.Unlock()
	return nil
}
func (r *LiveRuntime) processFor(ctx context.Context, key ProcessKey, binary string, settings LiveSettings) (*ChromeProcess, error) {
	r.processMu.Lock()
	defer r.processMu.Unlock()
	if existing := r.processes[key]; existing != nil {
		if !existing.IsDead() {
			return existing, nil
		}
		delete(r.processes, key)
		if e := r.retireProcess(ctx, existing); e != nil {
			return nil, e
		}
	}
	if len(r.processes) >= MaxProcesses {
		var idle *ChromeProcess
		for candidate, process := range r.processes {
			if process.SessionCount() == 0 || process.IsDead() {
				idle = process
				delete(r.processes, candidate)
				break
			}
		}
		if idle == nil {
			return nil, &LiveError{Kind: LiveConflict, Message: fmt.Sprintf("at most %d browser profiles can run at once — close a live tab first", MaxProcesses)}
		}
		if e := r.retireProcess(ctx, idle); e != nil {
			return nil, e
		}
	}
	proxy, e := r.getProxy(ctx)
	if e != nil {
		return nil, e
	}
	spec := LaunchSpec{Binary: binary, Build: settings.Build, Headed: settings.Headed, UserDataDir: key.UserDataDir(r.opts.DataDir), Viewport: DefaultViewport(), ExtraArgs: proxy.ChromeArgs(), LogPath: transcript.JoinPath(r.opts.DataDir, "browser", "logs", key.LogName())}
	options := r.opts.ProcessOptions
	if pin := r.pin(settings.Build, r.opts.Platform()); pin != nil {
		options.Version = pin.Version
	}
	process, e := r.opts.StartProcess(ctx, key, spec, settings.Downloads, key.DownloadsDir(r.opts.DataDir), options)
	if e != nil {
		r.retainFailedProcessCleanup(e)
		return nil, e
	}
	r.processes[key] = process
	return process, nil
}
func (r *LiveRuntime) ensureJanitor() {
	r.lifeMu.Lock()
	defer r.lifeMu.Unlock()
	if r.closing || r.janitor {
		return
	}
	r.janitor = true
	r.background.Add(1)
	go func() {
		defer r.background.Done()
		ticker := time.NewTicker(r.opts.SweepEvery)
		defer ticker.Stop()
		for {
			select {
			case <-r.ctx.Done():
				r.lifeMu.Lock()
				r.janitor = false
				r.lifeMu.Unlock()
				return
			case <-ticker.C:
			}
			_ = r.Sweep(r.ctx)
			r.lifeMu.Lock()
			r.sessionsMu.Lock()
			emptySessions := len(r.sessions) == 0
			r.sessionsMu.Unlock()
			emptyProcesses := false
			if r.processMu.TryLock() {
				emptyProcesses = len(r.processes) == 0
				r.processMu.Unlock()
			}
			if emptySessions && emptyProcesses {
				r.janitor = false
				r.lifeMu.Unlock()
				return
			}
			r.lifeMu.Unlock()
		}
	}()
}
func runtimeSeconds(seconds uint64) time.Duration {
	if seconds > uint64(math.MaxInt64)/uint64(time.Second) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(seconds) * time.Second
}

type runtimeSessionSnapshot struct {
	tabID   string
	session *LiveSession
}

func (r *LiveRuntime) sweepSessions(ctx context.Context, snapshot []runtimeSessionSnapshot, now time.Time, idleLimit time.Duration) {
	for _, entry := range snapshot {
		session := entry.session
		if !session.IsLive() {
			if session.ViewerCount() == 0 {
				r.closeSnapshot(ctx, entry.tabID, session, "closed")
			}
			continue
		}
		if idle := session.IdleFor(now); idle != nil && *idle >= idleLimit {
			r.closeSnapshot(ctx, entry.tabID, session, "idle")
		}
	}
}
func (r *LiveRuntime) Sweep(ctx context.Context) error {
	now := r.opts.Now()
	r.pruneRetiredSessions()
	r.sessionsMu.Lock()
	snapshot := make([]runtimeSessionSnapshot, 0, len(r.sessions))
	for tab, session := range r.sessions {
		snapshot = append(snapshot, runtimeSessionSnapshot{tab, session})
	}
	r.sessionsMu.Unlock()
	r.sweepSessions(ctx, snapshot, now, runtimeSeconds(r.Settings().IdleTimeoutSecs))
	if e := r.acquireOpen(ctx); e != nil {
		return e
	}
	defer r.releaseOpen()
	r.processMu.Lock()
	var stale []*ChromeProcess
	for key, process := range r.processes {
		empty := process.EmptyFor(now)
		if process.IsDead() || (process.SessionCount() == 0 && empty != nil && *empty >= ProcessIdleExitSecs*time.Second) {
			stale = append(stale, process)
			delete(r.processes, key)
		}
	}
	r.processMu.Unlock()
	var result error
	for _, process := range stale {
		result = errors.Join(result, r.retireProcess(ctx, process))
	}
	return result
}

// Shutdown cancels and joins all background ownership. A timed-out caller can
// retry; retained process handles are never discarded on an incomplete join.
func (r *LiveRuntime) Shutdown(ctx context.Context) error {
	r.shutdownMu.Lock()
	defer r.shutdownMu.Unlock()
	r.lifeMu.Lock()
	r.closing = true
	r.cancel()
	r.lifeMu.Unlock()
	if e := r.acquireOpen(ctx); e != nil {
		return e
	}
	defer r.releaseOpen()
	r.sessionsMu.Lock()
	tabs := make([]string, 0, len(r.sessions))
	for tab := range r.sessions {
		tabs = append(tabs, tab)
	}
	r.sessionsMu.Unlock()
	for _, tab := range tabs {
		r.Close(ctx, tab, "closed")
	}
	r.processMu.Lock()
	processes := make([]*ChromeProcess, 0, len(r.processes))
	for key, process := range r.processes {
		processes = append(processes, process)
		delete(r.processes, key)
	}
	r.processMu.Unlock()
	r.retiredMu.Lock()
	for process := range r.retired {
		processes = append(processes, process)
	}
	r.retiredMu.Unlock()
	var result error
	for _, process := range processes {
		result = errors.Join(result, r.retireProcess(ctx, process))
	}
	r.proxyMu.Lock()
	proxy := r.proxy
	r.proxyMu.Unlock()
	if proxy != nil {
		result = errors.Join(result, proxy.Close(ctx))
	}
	r.retiredMu.Lock()
	retiredSessions := make([]*LiveSession, 0, len(r.retiredSessions))
	for session := range r.retiredSessions {
		retiredSessions = append(retiredSessions, session)
	}
	r.retiredMu.Unlock()
	for _, session := range retiredSessions {
		select {
		case <-session.CloseDone():
			r.retiredMu.Lock()
			delete(r.retiredSessions, session)
			r.retiredMu.Unlock()
		case <-ctx.Done():
			return errors.Join(result, ctx.Err())
		}
	}
	r.retiredMu.Lock()
	failed := make(map[uint64]ProcessCleanupOwner, len(r.failedCleanups))
	for id, owner := range r.failedCleanups {
		failed[id] = owner
	}
	r.retiredMu.Unlock()
	for id, owner := range failed {
		if err := owner.WaitCleanup(ctx); err != nil {
			result = errors.Join(result, err)
			continue
		}
		r.retiredMu.Lock()
		delete(r.failedCleanups, id)
		r.retiredMu.Unlock()
	}
	r.backgroundJoinOnce.Do(func() { go func() { r.background.Wait(); close(r.backgroundJoined) }() })
	select {
	case <-r.backgroundJoined:
		return result
	case <-ctx.Done():
		return errors.Join(result, ctx.Err())
	}
}
