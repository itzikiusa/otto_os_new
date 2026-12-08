// Package sessionmanager owns real process generations and session lifecycle.
package sessionmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/accountsrepo"
	"otto/internal/activityrepo"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/namethemesrepo"
	"otto/internal/pty"
	"otto/internal/sessionmcp"
	"otto/internal/sessionmodel"
	"otto/internal/sessionnetwork"
	"otto/internal/sessions/names"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const InputWriteTimeout = 15 * time.Second
const SuspendGrace = 5 * time.Minute
const ViewHold = 3 * time.Minute
const ManualIdleSuspend = 24 * time.Hour
const ReapUnresumableGrace = 30 * time.Minute
const MaxLiveAgentSessions = 12
const CapMinQuiet = 2 * time.Minute
const RestartQuiet = 30 * time.Second
const SessionPersistenceSetting = "session_persistence"

// Home and IngestBase capture the daemon environment explicitly. Supplying a
// private Home also scopes the child's HOME and every native trust write.
type Options struct {
	// Immutable package-local seams retain the actual observer lifetime in tests.
	turnProbe        func(context.Context, *pty.Handle) turnProbeResult
	statusTickSource <-chan time.Time
	// RuntimeEnvironment is an optional immutable constructor snapshot. Nil
	// retains the existing process environment behavior.
	RuntimeEnvironment        *RuntimeEnvironment
	DataDir, Home, IngestBase string
	Isolated                  bool
	Settings                  meta.SettingsReader
	Holders                   *pty.HolderConfig
	Activity                  *activityrepo.Repo
	PreSpawnHook              PreSpawnHook
	OutputScanner             OutputScanner
	Networks                  *sessionnetwork.Networks
	ProviderAccounts          *accountsrepo.ProviderAccountsRepo
	ProviderAccountsRoot      string
	NameThemes                *namethemesrepo.NameThemesRepo
	// MCP is an explicitly composed real service; its lifetime must extend past
	// manager teardown. Auth is the same durable authority used for boot sweeps.
	MCP  *sessionmcp.Service
	Auth *auth.Repo
	// NativeClientVersion is trusted daemon build identity, not request metadata.
	NativeClientVersion string
	// Trusted host qualification only; never populated from a request. Nil uses
	// the actual CLI binary/profile allowlist qualified by native acceptance.
	NativeExperimentalQualifier func(context.Context, pty.PreparedStdio) (string, error)
}
type CreateRequest struct {
	Kind                                      sessionmodel.Kind
	Provider, Title, CWD, Model, ConnectionID *string
	Meta                                      json.RawMessage
}

// A nonzero-size opaque token names one installed PTY generation without
// retaining the heavy process handle after its owner releases it.
type sessionGeneration struct{ marker byte }

type sessionState struct {
	id               string
	slotOwners       int  // protected by Manager.mu; pre-publication holder capabilities
	durable, removed bool // protected by Manager.mu; removed pointers remain valid for existing owners

	capture *providerCapture

	lifecycle       lifecycleMutex
	submit          sync.Mutex
	control         sync.Mutex
	authority       authorityState
	generation      *sessionGeneration // protected by Manager.mu; changes on every PTY installation
	handle          *pty.Handle        // protected by Manager.mu
	native          *nativeGeneration  // protected by Manager.mu; optional stdio owner
	nativeEpoch     uint64             // never reused within this exact registry slot
	conns           map[uint64]struct{}
	owner           *uint64
	viewed, touched time.Time
	inputEpoch      uint64 // Manager.mu; admitted engagement invalidates pending completion
	turns           int
	grids           map[*GridSubscription]struct{}
	evictions       map[*EvictionSubscription]struct{}
	retiring        <-chan struct{}
	passive         bool
	observeCancel   context.CancelFunc
}
type Manager struct {
	idlePolicy         idlePolicyState
	captureMu          sync.Mutex
	captureTasks       sync.WaitGroup
	nestedResumeTasks  sync.WaitGroup
	nestedResumeClosed bool
	nestedResumeJobs   map[*pty.Handle]context.CancelFunc
	captureClosed      bool
	captureJobs        map[*providerCapture]context.CancelFunc

	repo               *sessionsrepo.Repo
	events             *events.Bus
	providers          *meta.Registry
	options            Options
	mu                 sync.Mutex
	sessions           map[string]*sessionState
	slotEpoch          uint64 // fences cold admission across exact registry removals
	shutdownMu         sync.Mutex
	spawnGate          sync.RWMutex
	shuttingDown       atomic.Bool
	permanentShutdown  atomic.Bool
	ingestTokens       map[string]string
	trust              *TrustStore
	deferred           map[string]string
	networks           *sessionnetwork.Networks
	activityMu         sync.Mutex
	activityClosed     bool
	activityTasks      sync.WaitGroup
	activityAdmissions sync.WaitGroup
	activityQueue      chan func()
	activityClose      sync.Once
	observerTasks      sync.WaitGroup
	observers          map[*pty.Handle]context.CancelFunc
	nativeObservers    map[*nativeGeneration]context.CancelFunc
	holderChildren     map[*pty.Handle]struct{} // original SpawnHeld capabilities, including retired generations

	// Copied constructor snapshot; no caller-owned pointers escape into Manager.
	runtimeEnvironment *RuntimeEnvironment
}

var connectionSequence atomic.Uint64

func New(repo *sessionsrepo.Repo, bus *events.Bus, providers *meta.Registry, options ...Options) *Manager {
	m := &Manager{repo: repo, events: bus, providers: providers, sessions: make(map[string]*sessionState), ingestTokens: make(map[string]string), deferred: make(map[string]string), observers: make(map[*pty.Handle]context.CancelFunc), nativeObservers: make(map[*nativeGeneration]context.CancelFunc)}
	if len(options) > 0 {
		m.options = options[0]
	}
	m.runtimeEnvironment = cloneRuntimeEnvironment(m.options.RuntimeEnvironment)
	m.options.RuntimeEnvironment = nil // never retain the caller-owned pointer
	m.networks = sessionnetwork.New(repo.Pool())
	if m.options.Home == "" {
		m.options.Home = os.Getenv("HOME")
	}
	if m.options.IngestBase == "" {
		m.options.IngestBase = os.Getenv("OTTO_INGEST_BASE")
		if strings.TrimSpace(m.options.IngestBase) == "" {
			m.options.IngestBase = "http://127.0.0.1:7700"
		}
	}
	e2e := strings.TrimSpace(runtimeE2E(m.runtimeEnvironment, func() string { return os.Getenv("OTTO_E2E") }))
	m.options.Isolated = m.options.Isolated || e2e == "1" || strings.EqualFold(e2e, "true")
	return m
}

func (m *Manager) refuse() error {
	if m.shuttingDown.Load() {
		return failure(core.Conflict, "the daemon is shutting down")
	}
	return nil
}
func (m *Manager) publish(e events.Event) {
	if m.events != nil {
		_, _ = m.events.Publish(e)
	}
}
func (m *Manager) Create(ctx context.Context, ws workspaces.Workspace, user string, req CreateRequest, override *pty.CommandSpec) (sessionmodel.Session, error) {
	return m.create(ctx, ws, user, req, override, nil)
}

// Owned startup returns only the capability captured under its slot lock.
func (m *Manager) CreateOwnedSession(ctx context.Context, ws workspaces.Workspace, user string, req CreateRequest, override *pty.CommandSpec) (sessionmodel.Session, *SessionRetirement, error) {
	var captured *SessionRetirement
	row, err := m.create(ctx, ws, user, req, override, &captured)
	return row, captured, err
}
func (m *Manager) create(ctx context.Context, ws workspaces.Workspace, user string, req CreateRequest, override *pty.CommandSpec, capture **SessionRetirement) (sessionmodel.Session, error) {
	var zero sessionmodel.Session
	if e := m.refuse(); e != nil {
		return zero, e
	}
	activation, e := sessionmcp.ActivationGate().Read(ctx)
	if e != nil {
		return zero, e
	}
	defer activation.Release()
	if override == nil && req.Kind != sessionmodel.Agent {
		return zero, failure(core.Invalid, "connection sessions are opened via POST /connections/{id}/open")
	}
	if req.Provider == nil {
		detail := "provider is required"
		if override == nil && req.Kind == sessionmodel.Agent {
			detail = "provider is required for agent sessions"
		}
		return zero, failure(core.Invalid, detail)
	}
	provider := *req.Provider
	if req.Kind != sessionmodel.Connection && req.Kind != sessionmodel.Agent {
		return zero, failure(core.Invalid, "invalid session kind")
	}
	raw := req.Meta
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if !json.Valid(raw) {
		return zero, failure(core.Invalid, "invalid session metadata")
	}
	var object map[string]json.RawMessage
	_ = json.Unmarshal(raw, &object)
	native, e := selectNativeTransport(req.Kind, provider, object)
	if e != nil {
		return zero, e
	}
	if native && capture != nil {
		return zero, failure(core.Conflict, "owned PTY startup cannot select native transport")
	}
	cwd := ws.RootPath
	if req.CWD != nil {
		cwd = *req.CWD
	}
	title := ""
	if req.Title != nil {
		title = *req.Title
	}
	var nameAllocated *names.Allocated
	if title == "" {
		if req.Kind == sessionmodel.Agent {
			nameAllocated = m.allocateSessionName(ctx, ws.ID, user)
		}
		if nameAllocated != nil {
			title = nameAllocated.Title
		} else {
			n, e := m.repo.CountByProvider(ctx, ws.ID, provider)
			if e != nil {
				return zero, e
			}
			title = fmt.Sprintf("%s #%d", provider, n+1)
		}
	}

	if object != nil {
		delete(object, "ui_control")
		if req.Model != nil {
			if model := strings.TrimSpace(*req.Model); model != "" {
				object["model"], _ = json.Marshal(model)
			}
		}
		if nameAllocated != nil {
			object["name_handle"], _ = json.Marshal(nameAllocated.Handle)
			object["name_full"], _ = json.Marshal(nameAllocated.Full)
		}
		source := "auto"
		if nameAllocated != nil {
			source = "theme"
		}
		if req.Title != nil && *req.Title != "" {
			source = "user"
		}
		object["title_source"], _ = json.Marshal(source)
		raw, _ = json.Marshal(object)
	}
	if e := m.checkLaunchPolicies(ctx, req.Kind, ws, cwd, object); e != nil {
		return zero, e
	}
	var spec pty.CommandSpec
	var providerID *string
	if override != nil {
		spec = cloneCommand(*override)
	} else if native {
		spec, e = m.nativeProviderCommand(cwd)
		if e != nil {
			return zero, e
		}
	} else {
		sid, e := newUUID()
		if e != nil {
			return zero, e
		}
		var e2 error
		spec, e2 = m.providerCommand(provider, sid, cwd, false, object)
		if e2 != nil {
			return zero, e2
		}
		if m.providers.SupportsResume(provider) && !m.providers.CapturesSessionID(provider) {
			providerID = &sid
		}
	}
	account, e := m.resolveAccount(ctx, user, provider, object)
	if e != nil {
		return zero, e
	}
	if e = validateLaunchAccount(spec, account); e != nil {
		return zero, e
	}
	if account != nil {
		object["account_label"], _ = json.Marshal(account.account.Label)
		raw, _ = json.Marshal(object)
	}

	row, e := m.repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: req.Kind, Provider: provider, Title: title, CWD: cwd, ProviderSessionID: providerID, ConnectionID: req.ConnectionID, CreatedBy: user, Meta: raw})
	if e != nil {
		return zero, e
	}
	var admittedSlot *sessionState
	rollback := func(e error) (sessionmodel.Session, error) {
		m.retireCredentials(ctx, row)
		if cleanup := m.repo.Delete(context.WithoutCancel(ctx), row.ID); cleanup != nil {
			return zero, fmt.Errorf("%w (rollback: %v)", e, cleanup)
		}
		m.mu.Lock()
		delete(m.ingestTokens, row.ID)
		m.mu.Unlock()
		if native {
			m.discardNativeAdmission(admittedSlot)
		}
		return zero, e
	}
	m.spawnGate.RLock()
	defer m.spawnGate.RUnlock()
	s, e := m.checkedSlot(ctx, row.ID)
	if e != nil {
		return rollback(e)
	}
	admittedSlot = s
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	m.mu.Lock()
	removed := s.removed || m.sessions[row.ID] != s
	m.mu.Unlock()
	if removed {
		return rollback(failure(core.NotFound, "session not found"))
	}
	if e = m.refuse(); e != nil {
		return rollback(e)
	}
	prepared, e := m.networksRuntime().Prepare(ctx, row)
	if e != nil {
		return rollback(e)
	}
	if prepared != nil {
		defer prepared.Close()
	}
	saved := func(key string) *uint16 {
		var n uint64
		if field, ok := object[key]; ok && json.Unmarshal(field, &n) == nil && string(field) != "null" {
			v := uint16(n)
			return &v
		}
		return nil
	}
	cols, rows := pty.ResolveGrid(saved("pty_cols"), saved("pty_rows"))
	_ = os.MkdirAll(cwd, 0755)
	if req.Kind == sessionmodel.Agent {
		if e = m.prepareAgent(ctx, &spec, row, ws, account); e != nil {
			return rollback(e)
		}
	}
	if e = applyLaunchAccount(&spec, account); e != nil {
		return rollback(e)
	}
	applyNetworkEnv(&spec, prepared)
	var experimental *nativeExperimentalProfile
	if native {
		experimental, e = m.prepareNativeExperimental(ctx, row, spec)
		if e != nil {
			return rollback(e)
		}
	}
	m.applySandbox(ctx, &spec, row)
	if native {
		if e = m.startNative(ctx, row, s, spec, prepared, experimental); e != nil {
			return rollback(e)
		}
		m.publish(events.SessionCreated{Session: row})
		m.recordLifecycle(row, "Native transport started · "+row.Provider)
		return row, nil
	}
	h, e := m.spawnPTY(ctx, row, spec, cols, rows)
	if e != nil {
		return rollback(e)
	}
	if e = m.refuse(); e != nil {
		_ = h.Kill()
		go func() { _, _ = h.Wait(context.Background()); _ = h.Close() }()
		return rollback(e)
	}
	m.mu.Lock()
	s.handle = h
	s.generation = &sessionGeneration{}
	s.touched = time.Now()
	m.publishGridLocked(s)
	m.mu.Unlock()
	if capture != nil {
		*capture = m.originalRetirement(s, row.ID, h)
	}
	m.publish(events.SessionCreated{Session: row})
	m.recordLifecycle(row, "Session started · "+row.Provider)
	m.startObserver(row, h, s, false, prepared)
	return row, nil
}
func (m *Manager) startObserver(row sessionmodel.Session, h *pty.Handle, s *sessionState, readopted bool, prepared ...*sessionnetwork.Prepared) {
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	s.observeCancel = cancel
	m.observers[h] = cancel
	m.mu.Unlock()
	exited := make(chan struct{})
	var network *sessionnetwork.Prepared
	if len(prepared) > 0 {
		network = prepared[0]
	}
	m.networksRuntime().Activate(row.ID, network, exited)
	m.startProviderCapture(row, h, s)
	stopScanner := m.startOutputScanner(ctx, row, h)
	m.observerTasks.Add(1)
	go func() {
		defer m.observerTasks.Done()
		defer cancel()
		defer stopScanner()
		defer func() { m.mu.Lock(); delete(m.observers, h); m.mu.Unlock() }()
		m.observe(ctx, row, h, s, exited, readopted)
	}()
}
func (m *Manager) observe(ctx context.Context, row sessionmodel.Session, h *pty.Handle, s *sessionState, exited chan struct{}, readopted bool) {
	ticksCtx, stopTicks := context.WithCancel(ctx)
	ticksDone := make(chan struct{})
	go func() { defer close(ticksDone); m.statusTicks(ticksCtx, row, h, s, readopted) }()
	defer func() { stopTicks(); <-ticksDone }()
	if _, e := h.Wait(ctx); e != nil {
		_ = h.Close()
		return
	}
	close(exited)
	stopTicks()
	<-ticksDone
	// Drain output before retiring scanner/handle state, as in the source task.
	select {
	case <-h.OutputClosed():
	case <-time.After(time.Second):
	}
	if e := s.lifecycle.lockContext(ctx); e != nil {
		_ = h.Close()
		return
	}
	defer s.lifecycle.Unlock()
	m.mu.Lock()
	same := s.handle == h
	m.mu.Unlock()
	if same {
		if fresh, e := m.repo.Get(context.WithoutCancel(ctx), row.ID); e == nil {
			m.retireCredentials(ctx, fresh)
		}
		m.networksRuntime().Clear(row.ID)
		if e := m.repo.UpdateStatus(context.Background(), row.ID, sessionmodel.Exited); e == nil {
			m.publish(events.SessionStatus{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Status: sessionmodel.Exited})
		}
		m.mu.Lock()
		if s.handle == h {
			s.handle = nil
			m.publishGridLocked(s)
		}
		m.mu.Unlock()
	}
	_ = h.Close()
}
func (m *Manager) LiveHandle(id string) *pty.Handle {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[id]; s != nil {
		return s.handle
	}
	return nil
}
func (m *Manager) IsLive(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	return s != nil && (s.handle != nil || nativeAliveLocked(s))
}
func (m *Manager) LiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, s := range m.sessions {
		if s.handle != nil || nativeAliveLocked(s) {
			n++
		}
	}
	return n
}
func (m *Manager) Get(ctx context.Context, id string) (sessionmodel.Session, error) {
	return m.repo.Get(ctx, id)
}
func (m *Manager) killLocked(ctx context.Context, id string, s *sessionState) error {
	row, e := m.repo.Get(ctx, id)
	if e != nil {
		return e
	}
	m.mu.Lock()
	h := s.handle
	native := m.detachNativeLocked(s)
	m.mu.Unlock()
	closeNative(native)
	if h != nil {
		if e = h.Kill(); e != nil {
			return e
		}
		s.retiring = retireExit(h)
		m.mu.Lock()
		if s.handle == h {
			s.handle = nil
			m.publishGridLocked(s)
		}
		m.mu.Unlock()
	}
	m.networksRuntime().Clear(id)
	m.retireCredentials(ctx, row)
	if e = m.repo.UpdateStatus(ctx, id, sessionmodel.Exited); e != nil {
		return e
	}
	m.recordLifecycle(row, "Killed")
	m.publish(events.SessionStatus{SessionID: id, WorkspaceID: row.WorkspaceID, Status: sessionmodel.Exited})
	return nil
}
func (m *Manager) KillSession(ctx context.Context, id string) error {
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return e
	}
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	return m.killLocked(ctx, id, s)
}
func (m *Manager) ShutdownAll(ctx context.Context) (int, error) {
	m.shutdownMu.Lock()
	defer m.shutdownMu.Unlock()
	m.shuttingDown.Store(true)
	defer func() {
		if !m.permanentShutdown.Load() {
			m.shuttingDown.Store(false)
		}
	}()
	return m.shutdown(ctx)
}
