package jupyter

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	startTimeout     = 30 * time.Second
	readyRound       = time.Second
	heartbeatPeriod  = 5 * time.Second
	heartbeatTimeout = 3 * time.Second
	heartbeatLimit   = 3
	interruptTimeout = 5 * time.Second
	debugTimeout     = 5 * time.Second
)

type Phase string

const (
	New              Phase = "new"
	Prepared         Phase = "prepared"
	Starting         Phase = "starting"
	ReleasingAttempt Phase = "releasing_attempt"
	Ready            Phase = "ready"
	Dead             Phase = "dead"
	Stopping         Phase = "stopping"
	Stopped          Phase = "stopped"
)

type InterruptMode string

const (
	SignalInterrupt  InterruptMode = "signal"
	MessageInterrupt InterruptMode = "message"
)

type Config struct {
	GenerationID  string
	InterruptMode InterruptMode

	// The caller supplies a fresh UUID for every message in the generation.
	NewMessageID func() string
}

// All methods run on one serialized owner. Effects are interpreted by the future
// pipe, process and clock adapter. This package does not open or close resources.
type Generation struct {
	config  Config
	key     string
	session string
	phase   Phase
	status  KernelStatus

	lastRequest   uint64
	prepareID     uint64
	startID       uint64
	attempts      int
	lease         string
	releasedLease string
	kernelPID     int
	registered    bool
	connected     bool
	exited        bool
	startBy       time.Time
	info          information
	heartbeat     pulse

	writes          map[string]pendingWrite
	run             *execution
	input           *inputRequest
	interrupts      map[uint64]time.Time
	debug           map[string]*debugRequest
	debugSeq        int64
	stopID          uint64
	stopGrace       time.Duration
	stopBy          time.Time
	cleanupRequired bool
	cleaned         bool
}

type KernelStatus struct {
	State    string
	ExitCode *int
	Debugger bool
}

type Effect interface{ generationEffect() }

type Write struct {
	Channel     Channel
	MessageID   string
	Frames      [][]byte
	HeartbeatID uint64
}

func (Write) generationEffect() {}

type ActionKind string

const (
	AllowKernelExec ActionKind = "allow_kernel_exec"
	ReleaseAttempt  ActionKind = "release_attempt"
	RetryPorts      ActionKind = "retry_ports"
	ResetHeartbeat  ActionKind = "reset_heartbeat"
	SignalKernel    ActionKind = "signal_kernel"
	CleanResources  ActionKind = "clean_resources"
)

type Action struct {
	Kind    ActionKind
	Lease   string
	Force   bool
	StartID uint64
}

func (Action) generationEffect() {}

type Notice struct {
	Kind    string
	Request uint64
	Value   any
}

func (Notice) generationEffect() {}

type LaunchLease struct {
	Lease string
	PID   int
	PGID  int
}

type ReadyResult struct {
	SessionID string
	Debugger  bool
	KernelPID int
}

type StopResult struct {
	Reaped                bool
	RemovedConnectionFile bool
}

type Failure struct {
	Reason   string
	Message  string
	ExitCode *int
}

type information struct {
	id       string
	deadline time.Time
	info     json.RawMessage
	seenIO   bool
}

type pulse struct {
	id       uint64
	sent     bool
	deadline time.Time
	next     time.Time
	misses   int
}

type writeKind uint8

const (
	writeInfo writeKind = iota
	writeExecute
	writeInput
	writeInterrupt
	writeDebug
	writeStop
)

type pendingWrite struct {
	kind      writeKind
	request   uint64
	executeID uint64
}

func NewGeneration(config Config) (*Generation, error) {
	if config.GenerationID == "" || config.NewMessageID == nil {
		return nil, errors.New("incomplete Jupyter generation configuration")
	}
	if config.InterruptMode != SignalInterrupt && config.InterruptMode != MessageInterrupt {
		return nil, errors.New("invalid Jupyter interrupt mode")
	}
	return &Generation{
		config: config, phase: New, status: KernelStatus{State: "starting"},
		writes: make(map[string]pendingWrite), interrupts: make(map[uint64]time.Time),
		debug: make(map[string]*debugRequest),
	}, nil
}

func (g *Generation) Phase() Phase { return g.phase }

func notice(kind string, request uint64, value any) Notice {
	return Notice{Kind: kind, Request: request, Value: value}
}

// The pipe assigns increasing command numbers. The adapter maps these back to its
// opaque wire IDs. A high-water mark rejects replays without retaining old IDs.
func (g *Generation) request(id uint64) error {
	if id <= g.lastRequest {
		return errors.New("stale Jupyter command id")
	}
	g.lastRequest = id
	return nil
}

// Prepare records a completed, pre-launch sibling capability check.
func (g *Generation) Prepare(id uint64, pyZMQVersion string) ([]Effect, error) {
	if err := g.request(id); err != nil {
		return nil, err
	}
	if g.phase != New || pyZMQVersion == "" {
		return nil, errors.New("Jupyter generation already prepared")
	}
	g.phase, g.prepareID = Prepared, id
	return []Effect{notice("prepared", id, pyZMQVersion)}, nil
}

// Start consumes the prepared id once. The external owner controls actual spawn.
func (g *Generation) Start(id, prepared uint64) error {
	if err := g.request(id); err != nil {
		return err
	}
	if g.phase != Prepared || g.prepareID != prepared {
		return errors.New("Jupyter generation cannot start")
	}
	g.phase, g.startID, g.attempts = Starting, id, 1
	return nil
}

func (g *Generation) owns(lease string) bool {
	return lease != "" && lease == g.lease
}

// KernelSpawned is called for a gated child before the real kernelspec can exec.
func (g *Generation) KernelSpawned(lease LaunchLease, session, connectionKey string, now time.Time) ([]Effect, error) {
	if g.phase != Starting || g.lease != "" || lease.Lease == "" || lease.Lease == g.releasedLease || lease.PID <= 1 || lease.PGID != lease.PID {
		return nil, errors.New("invalid Jupyter kernel lease")
	}
	if session == "" || connectionKey == "" || session == g.session || connectionKey == g.key {
		return nil, errors.New("Jupyter attempt needs a fresh session and connection key")
	}
	g.session, g.key = session, connectionKey
	g.lease, g.kernelPID = lease.Lease, lease.PID
	g.startBy = now.Add(startTimeout)
	return []Effect{notice("kernel_spawned", g.startID, lease), notice("kernel_status", 0, g.snapshot())}, nil
}

func (g *Generation) RegisterGroup(id, startID uint64, lease string) ([]Effect, error) {
	if err := g.request(id); err != nil {
		return nil, err
	}
	if g.phase != Starting || g.registered || !g.owns(lease) || g.startID != startID {
		return nil, errors.New("cannot register Jupyter kernel group")
	}
	g.registered = true
	return []Effect{notice("group_accepted", id, lease), Action{Kind: AllowKernelExec, Lease: lease}}, nil
}

func (g *Generation) Connected(lease string, now time.Time) ([]Effect, error) {
	if g.phase != Starting || !g.owns(lease) || !g.registered || g.connected {
		return nil, errors.New("Jupyter transport cannot connect")
	}
	g.connected = true
	return g.probe(now)
}

func (g *Generation) write(channel Channel, kind writeKind, request uint64, msgType string, parent *header, content any, now time.Time) (Write, error) {
	id := g.config.NewMessageID()
	if _, exists := g.writes[id]; exists {
		return Write{}, errors.New("Jupyter message id reused")
	}
	frames, err := outbound(g.key, g.session, id, msgType, parent, content, now)
	if err != nil {
		return Write{}, err
	}
	g.writes[id] = pendingWrite{kind: kind, request: request}
	return Write{Channel: channel, MessageID: id, Frames: frames}, nil
}

func (g *Generation) probe(now time.Time) ([]Effect, error) {
	out, err := g.write(Shell, writeInfo, g.startID, "kernel_info_request", nil, struct{}{}, now)
	if err != nil {
		return nil, err
	}
	g.info = information{id: out.MessageID}
	return []Effect{out}, nil
}

func (g *Generation) setStatus(state string, code *int) []Effect {
	if g.status.State == "dead" || (g.status.State == state && equalCode(g.status.ExitCode, code)) {
		return nil
	}
	g.status.State, g.status.ExitCode = state, cloneCode(code)
	return []Effect{notice("kernel_status", 0, g.snapshot())}
}

func (g *Generation) snapshot() KernelStatus {
	status := g.status
	status.ExitCode = cloneCode(status.ExitCode)
	return status
}

func equalCode(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func cloneCode(code *int) *int {
	if code == nil {
		return nil
	}
	copy := *code
	return &copy
}

func isDue(now, deadline time.Time) bool {
	return !deadline.IsZero() && !now.Before(deadline)
}

// Receive applies only signed frames from the current generation/attempt. The
// kernel owns its own header.session. Correlation uses only the verified parent.
func (g *Generation) Receive(generation, lease string, channel Channel, frames [][]byte, now time.Time) []Effect {
	if generation != g.config.GenerationID || !g.owns(lease) || !g.connected || g.phase == Dead || g.phase == Stopped || g.phase == ReleasingAttempt || g.cleanupRequired {
		return nil
	}
	switch channel {
	case Shell, IOPub, Stdin, Control:
	default:
		return nil
	}
	incoming, valid := authenticate(g.key, frames)
	if !valid {
		return nil
	}
	var out []Effect
	if channel == IOPub && incoming.header.Type == "status" {
		var status struct {
			State *string `json:"execution_state"`
		}
		if json.Unmarshal(incoming.content, &status) == nil && status.State != nil {
			out = append(out, g.setStatus(*status.State, nil)...)
			if *status.State == "dead" {
				if g.phase == Starting {
					return append(out, g.startupFailed("kernel_exit", "", nil)...)
				}
				if g.phase == Ready {
					return append(out, g.markDead(nil)...)
				}
			}
			if g.status.State != "busy" {
				out = append(out, g.completeInterrupts()...)
			}
		}
	}
	if incoming.parent == nil {
		return out
	}
	parent := incoming.parent.MessageID
	if g.phase == Starting && parent == g.info.id {
		switch {
		case channel == IOPub:
			g.info.seenIO = true
		case channel == Shell && incoming.header.Type == "kernel_info_reply":
			g.info.info = incoming.content
		}
		if g.info.info != nil && g.info.seenIO && g.status.State != "dead" {
			delete(g.writes, g.info.id)
			g.status.Debugger = debuggerAdvertised(g.info.info)
			out = append(out, g.setStatus("idle", nil)...)
			g.phase = Ready
			g.heartbeat.next = now.Add(heartbeatPeriod)
			out = append(out, notice("ready", g.startID, ReadyResult{g.session, g.status.Debugger, g.kernelPID}))
		}
		return out
	}
	if run := g.run; run != nil && parent == run.wireID {
		out = append(out, g.receiveExecution(channel, incoming)...)
	}
	if req := g.debug[parent]; req != nil {
		if channel == Control && incoming.header.Type == "debug_reply" {
			delete(g.writes, parent)
			delete(g.debug, parent)
			out = append(out, notice("debug_done", req.id, incoming.content))
		} else {
			req.deadline = now.Add(req.timeout)
		}
	}
	return out
}

func debuggerAdvertised(raw json.RawMessage) bool {
	var info map[string]json.RawMessage
	if json.Unmarshal(raw, &info) != nil {
		return false
	}
	var supported bool
	if json.Unmarshal(info["debugger"], &supported) == nil && supported {
		return true
	}
	var flags []json.RawMessage
	if json.Unmarshal(info["supported_features"], &flags) == nil {
		for _, flag := range flags {
			var name string
			if json.Unmarshal(flag, &name) == nil && name == "debugger" {
				return true
			}
		}
	}
	return false
}

func (g *Generation) startupFailed(reason, message string, code *int) []Effect {
	if g.phase != Starting && g.phase != ReleasingAttempt {
		return nil
	}
	g.phase = Dead
	out := g.setStatus("dead", code)
	clear(g.writes)
	out = append(out, notice("start_failed", g.startID, Failure{reason, message, cloneCode(code)}))
	return append(out, g.clean(!g.exited)...)
}

// StartupFailed is for owner-proven start errors that are not port collisions.
func (g *Generation) StartupFailed(lease, stage, message string) []Effect {
	if g.lease != lease {
		return nil
	}
	return g.startupFailed(stage, message, nil)
}

// KernelExited classifies only a genuine exited kernel. The owner establishes the
// native startup-only Address already in use diagnostic before setting portInUse.
func (g *Generation) KernelExited(lease string, exitCode *int, portInUse bool) []Effect {
	if !g.owns(lease) || g.exited {
		return nil
	}
	g.exited = true
	switch g.phase {
	case Starting:
		if portInUse && g.attempts == 1 {
			g.phase = ReleasingAttempt
			g.connected = false
			clear(g.writes)
			return []Effect{Action{Kind: ReleaseAttempt, Lease: lease, StartID: g.startID}}
		}
		if portInUse {
			return g.startupFailed("ports_taken_twice", "", exitCode)
		}
		return g.startupFailed("kernel_exit", "", exitCode)
	case Ready:
		return g.markDead(exitCode)
	case Stopping:
		return append(g.markDead(exitCode), g.clean(false)...)
	default:
		return nil
	}
}

func (g *Generation) AttemptReleased(lease string) []Effect {
	if g.phase != ReleasingAttempt || !g.owns(lease) {
		return nil
	}
	g.phase = Starting
	g.attempts++
	g.releasedLease = lease
	g.lease, g.registered, g.exited = "", false, false
	g.info = information{}
	g.status = KernelStatus{State: "starting"}
	g.startBy = time.Time{}
	return []Effect{Action{Kind: RetryPorts, StartID: g.startID}}
}

func (g *Generation) markDead(code *int) []Effect {
	if g.phase != Stopping {
		g.phase = Dead
	}
	out := g.setStatus("dead", code)
	if g.run != nil {
		out = append(out, g.finishExecution("dead", code)...)
	}
	out = append(out, g.completeInterrupts()...)
	for _, id := range orderedDebug(g.debug) {
		delete(g.writes, id)
		out = append(out, notice("debug_failed", g.debug[id].id,
			Failure{Reason: "closed", Message: "kernel control channel closed"}))
	}
	clear(g.debug)
	return append(out, g.failPendingWrites()...)
}

func (g *Generation) clean(force bool) []Effect {
	if g.cleanupRequired {
		return nil
	}
	g.cleanupRequired = true
	return []Effect{Action{Kind: CleanResources, Lease: g.lease, Force: force}}
}

// Cleaned is the owner's verified teardown acknowledgement, never a request to
// start another generation. Retry uses the separate AttemptReleased callback.
func (g *Generation) Cleaned(lease string) []Effect {
	if g.lease != lease || !g.cleanupRequired || g.cleaned {
		return nil
	}
	g.connected, g.exited, g.cleaned = false, true, true
	g.key = ""
	if g.phase != Stopping {
		return nil
	}
	g.phase = Stopped
	return []Effect{notice("stopped", g.stopID, StopResult{Reaped: true, RemovedConnectionFile: true})}
}

func (g *Generation) TransportLost(lease string) []Effect {
	if !g.owns(lease) || g.phase == Stopped || g.phase == ReleasingAttempt {
		return nil
	}
	g.connected = false
	if g.phase == Starting {
		return g.startupFailed("transport", "kernel channel closed", nil)
	}
	var out []Effect
	if g.phase == Ready || g.phase == Stopping {
		out = g.markDead(nil)
	}
	out = append(out, g.failPendingWrites()...)
	return append(out, g.clean(!g.exited)...)
}

func (g *Generation) Heartbeat(lease string, id uint64, ok bool, now time.Time) []Effect {
	if g.phase != Ready || !g.owns(lease) || !g.heartbeat.sent || g.heartbeat.id != id {
		return nil
	}
	g.heartbeat.sent = false
	g.heartbeat.deadline = time.Time{}
	g.heartbeat.next = now.Add(heartbeatPeriod)
	if ok {
		g.heartbeat.misses = 0
		return nil
	}
	g.heartbeat.misses++
	if g.heartbeat.misses >= heartbeatLimit {
		return append(g.markDead(nil), g.clean(!g.exited)...)
	}
	return []Effect{Action{Kind: ResetHeartbeat, Lease: lease}}
}

// Advance processes explicit timer input; neither this method nor the package
// creates a timer. Adapters must schedule delivery even when pipe output is busy.
func (g *Generation) Advance(now time.Time) []Effect {
	var out []Effect
	if g.phase == Starting {
		if isDue(now, g.startBy) {
			return g.startupFailed("timeout", "kernel did not answer within 30 s", nil)
		}
		if isDue(now, g.info.deadline) {
			delete(g.writes, g.info.id)
			effects, err := g.probe(now)
			if err != nil {
				return g.startupFailed("kernel_info", err.Error(), nil)
			}
			return effects
		}
	}
	if g.phase == Ready {
		switch {
		case g.heartbeat.sent && isDue(now, g.heartbeat.deadline):
			out = append(out, g.Heartbeat(g.lease, g.heartbeat.id, false, now)...)
		case !g.heartbeat.sent && isDue(now, g.heartbeat.next):
			g.heartbeat.id++
			g.heartbeat.sent = true
			g.heartbeat.deadline = now.Add(heartbeatTimeout)
			out = append(out, Write{Channel: Heartbeat, HeartbeatID: g.heartbeat.id, Frames: [][]byte{[]byte("ping")}})
		}
	}
	if g.phase == Stopping && isDue(now, g.stopBy) {
		g.stopBy = time.Time{}
		out = append(out, g.markDead(nil)...)
		out = append(out, g.clean(!g.exited)...)
	}
	return append(out, g.advanceOperations(now)...)
}

// NextDeadline lets an event loop use one timer without duplicating protocol timing.
func (g *Generation) NextDeadline() time.Time {
	var next time.Time
	consider := func(t time.Time) {
		if !t.IsZero() && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	switch g.phase {
	case Starting:
		consider(g.startBy)
		consider(g.info.deadline)
	case Ready:
		if g.heartbeat.sent {
			consider(g.heartbeat.deadline)
		} else {
			consider(g.heartbeat.next)
		}
	case Stopping:
		consider(g.stopBy)
	}
	if g.run != nil {
		consider(g.run.deadline)
	}
	for _, deadline := range g.interrupts {
		consider(deadline)
	}
	for _, request := range g.debug {
		consider(request.deadline)
	}
	return next
}

func (g *Generation) deadError() error {
	if g.status.ExitCode == nil {
		return errors.New("The kernel stopped. Restart to continue.")
	}
	return fmt.Errorf("The kernel stopped (exit code %d). Restart to continue.", *g.status.ExitCode)
}
