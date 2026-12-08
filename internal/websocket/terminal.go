package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	ws "github.com/gorilla/websocket"
	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
)

type TerminalConfig struct {
	Policy        *TerminalPolicy
	Manager       *sessionmanager.Manager
	Reauth        *ReauthRegistry
	ResourceBound func(sessionmodel.Session) bool
}

// Terminal serves the actual manager-backed /ws/term/{session_id} transport.
// ServeSession lets the host router supply the decoded path parameter.
type Terminal struct {
	config    TerminalConfig
	lifecycle Events
	timings   socketTimings
	revive    time.Duration
}

func NewTerminal(c TerminalConfig) (*Terminal, error) {
	if c.Policy == nil || c.Manager == nil || c.ResourceBound == nil {
		return nil, fmt.Errorf("terminal transport requires policy, actual session manager and resource classifier")
	}
	if c.Reauth == nil {
		c.Reauth = ProcessReauthRegistry()
	}
	return &Terminal{config: c, lifecycle: Events{leases: map[*eventLease]struct{}{}}, timings: socketTimings{ping: 30 * time.Second, inbound: 60 * time.Second, send: 10 * time.Second}, revive: time.Second}, nil
}
func (h *Terminal) Close() { h.lifecycle.Close() }
func (h *Terminal) ServeSession(w http.ResponseWriter, r *http.Request, id string) {
	lease, ok := h.lifecycle.admit(r.Context())
	if !ok {
		http.Error(w, "terminal transport closed", 503)
		return
	}
	defer h.lifecycle.release(lease)
	r = r.WithContext(lease.ctx)
	// Unlike events, the source terminal route's authentication middleware runs
	// before the upgrade and query extractors.
	a, e := h.config.Policy.Authorize(r, id)
	if e != nil {
		var gate *TerminalGateError
		if errors.As(e, &gate) {
			gate.Write(w)
		} else {
			writeProblem(w, e)
		}
		return
	}
	if !checkUpgrade(w, r) {
		return
	}
	view, e := attachViewOnly(r.URL.RawQuery)
	if e != nil {
		http.Error(w, "Failed to deserialize query string", 400)
		return
	}
	current, e := h.config.Manager.Get(r.Context(), id)
	if e != nil {
		status := 503
		if kind, _ := errorKind(e); kind == core.NotFound {
			status = 404
		}
		gateError(status, e).Write(w)
		return
	}
	var object map[string]json.RawMessage
	var transport string
	_ = json.Unmarshal(current.Meta, &object)
	_ = json.Unmarshal(object["agent_transport"], &transport)
	if transport == "codex_app_server" {
		// Keep authentication and the fresh row lookup before this rejection;
		// no WebSocket, manager attachment or EnsureLive may precede it.
		writeProblem(w, core.Error{Kind: core.Conflict, Detail: "native sessions do not expose a raw terminal; use checked native session control"})
		return
	}
	conn, e := upgradeSocketLimit(w, r, func(raw net.Conn) bool { return h.lifecycle.bind(lease, raw) }, 16*1024*1024)
	if e != nil {
		return
	}
	defer conn.Close()
	h.serveTerminal(r.Context(), conn, a, view)
}

type terminalOutput struct {
	data []byte
	err  error
}
type terminalWatch struct {
	allowed bool
	err     error
}

// Only one producer publishes this watch. A blocked socket observes the
// latest verdict, as Tokio watch does, rather than every intermediate value.
func publishTerminalWatch(ch chan terminalWatch, v terminalWatch) {
	select {
	case ch <- v:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	ch <- v
}

type terminalConn struct {
	host                         *Terminal
	ctx                          context.Context
	socket                       *ws.Conn
	access                       TerminalAccess
	connID                       uint64
	view, canInput               bool
	handle                       *pty.Handle
	streamHandle                 *pty.Handle
	output                       *pty.OutputSubscription
	out                          <-chan terminalOutput
	exit                         <-chan int
	handleCancel                 context.CancelFunc
	handleDone                   chan struct{}
	received                     atomic.Uint64
	delivered                    uint64
	flow                         FlowGate
	credit                       *CreditGate
	binary                       bool
	history                      int
	warnedForbidden, warnedInput bool
	input                        *terminalInputQueue
	lastGrid                     string
}

func (t *terminalConn) send(kind int, b []byte) error {
	_ = t.socket.SetWriteDeadline(time.Now().Add(t.host.timings.send))
	return t.socket.WriteMessage(kind, b)
}
func (t *terminalConn) text(s string) error { return t.send(ws.TextMessage, []byte(s)) }
func (t *terminalConn) json(v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return t.send(ws.TextMessage, b)
}
func (t *terminalConn) grid() error {
	g := t.host.config.Manager.GridState(t.access.Session.ID)
	owner := "none"
	if g.Owner != nil {
		owner = "other"
		if *g.Owner == t.connID {
			owner = "self"
		}
	}
	b, _ := json.Marshal(map[string]any{"type": "grid", "cols": g.Cols, "rows": g.Rows, "owner": owner})
	if string(b) == t.lastGrid {
		return nil
	}
	if e := t.send(ws.TextMessage, b); e != nil {
		return e
	}
	t.lastGrid = string(b)
	return nil
}
func (t *terminalConn) stopHandle() {
	if t.handleCancel != nil {
		t.handleCancel()
		<-t.handleDone
		t.handleCancel = nil
	}
	if t.output != nil {
		t.output.Close()
		t.output = nil
	}
	t.out = nil
	t.exit = nil
}
func (t *terminalConn) streams(h *pty.Handle, sub *pty.OutputSubscription) {
	exited := h == t.streamHandle && t.exit == nil
	t.stopHandle()
	t.handle = h
	t.streamHandle = h
	t.output = sub
	t.received.Store(0)
	t.delivered = 0
	ctx, cancel := context.WithCancel(t.ctx)
	t.handleCancel = cancel
	t.handleDone = make(chan struct{})
	out := make(chan terminalOutput)
	exitCodes := make(chan int, 1)
	t.out = out
	t.exit = exitCodes
	if exited {
		t.exit = nil
	}
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		for {
			b, e := sub.Recv(ctx)
			if ctx.Err() != nil {
				return
			}
			if e == nil {
				if more, e2 := sub.TryRecv(); e2 == nil {
					buf := append(append(make([]byte, 0, len(b)+len(more)), b...), more...)
					for len(buf) < 64*1024 {
						next, e3 := sub.TryRecv()
						if e3 != nil {
							break
						}
						buf = append(buf, next...)
					}
					b = buf
				}
			}
			t.received.Add(1)
			select {
			case out <- terminalOutput{b, e}:
			case <-ctx.Done():
				return
			}
			if errors.Is(e, io.EOF) {
				return
			}
		}
	}()
	go func() {
		defer workers.Done()
		code, e := h.Wait(ctx)
		if e == nil {
			select {
			case exitCodes <- code:
			case <-ctx.Done():
			}
		}
	}()
	go func() { workers.Wait(); close(t.handleDone) }()
}
func (t *terminalConn) snapshot() error {
	if t.handle == nil {
		return t.text(buildSnapshot(nil, 0, false).Header())
	}
	type builtSnapshot struct {
		frame  Snapshot
		header string
		output *pty.OutputSubscription
	}
	prepared, e := terminalWork(t.ctx, func() builtSnapshot {
		screen, output := t.handle.CaptureAndSubscribe()
		completed := false
		defer func() {
			if !completed {
				output.Close()
			}
		}()
		data := screen.Format(t.history)
		frame := Snapshot{Data: data, Epoch: t.handle.SpawnSeq(), Binary: t.binary && len(data) > 0}
		prepared := builtSnapshot{frame, frame.Header(), output}
		completed = true
		return prepared
	})
	if e != nil {
		if !errors.Is(e, errTerminalWorkPanic) {
			return e
		}
		// The source drops the old backlog and sends an empty ignored snapshot
		// after formatter failure. A replacement receiver starts at that tail.
		epoch := uint64(0)
		if t.streamHandle != t.handle || t.out == nil {
			epoch = t.handle.SpawnSeq()
		}
		frame := Snapshot{Epoch: epoch}
		prepared = builtSnapshot{frame, frame.Header(), t.handle.Subscribe()}
	}

	t.streams(t.handle, prepared.output)
	if e := t.text(prepared.header); e != nil {
		return e
	}
	if prepared.frame.Binary {
		if e := t.send(ws.BinaryMessage, prepared.frame.Data); e != nil {
			return e
		}
	}
	if t.credit != nil {
		t.credit.Superseded()
	}
	return nil
}
func (t *terminalConn) revive() (bool, error) {
	h := t.host.config.Manager.LiveHandle(t.access.Session.ID)
	if h == nil || h == t.handle {
		return false, nil
	}
	t.handle = h
	if e := t.text(`{"type":"status","status":"running"}`); e != nil {
		return false, e
	}
	if e := t.snapshot(); e != nil {
		return false, e
	}
	return true, nil
}
func (t *terminalConn) step(s CreditStep) error {
	switch s.Kind {
	case CreditSend:
		return t.send(ws.BinaryMessage, s.Data)
	case CreditResync:
		return t.snapshot()
	}
	return nil
}
func (t *terminalConn) resume() error {
	if t.output == nil || t.handle == nil {
		return nil
	}
	pending := t.received.Load() > t.delivered
	if !pending {
		if _, e := t.output.TryRecv(); e == nil {
			pending = true
		} else {
			var lag *pty.LaggedError
			pending = errors.As(e, &lag)
		}
	}
	if pending {
		return t.snapshot()
	}
	return nil
}
func (t *terminalConn) resize(cols, rows *uint16) {
	if cols != nil && rows != nil && t.canInput && t.host.config.Manager.MayResize(t.access.Session.ID, t.connID) {
		_ = t.host.config.Manager.HumanResize(t.ctx, t.access.Session.ID, t.access.User.ID, t.access.Scoped, *cols, *rows)
	}
}
func (t *terminalConn) frame(f ClientFrame) error {
	m := t.host.config.Manager
	id := t.access.Session.ID
	now := time.Now()
	switch v := f.(type) {
	case InputFrame:
		if !t.canInput {
			if !t.warnedForbidden {
				t.warnedForbidden = true
				return t.text(`{"type":"error","code":"forbidden","message":"viewers cannot send input"}`)
			}
			return nil
		}
		b, e := decodeInput(v.Data)
		if e != nil {
			return nil
		}
		if t.exit == nil {
			if _, e = t.revive(); e != nil {
				return e
			}
		}
		if wakesOnInput(t.view, v.User, t.exit != nil) {
			if m.EnsureLive(t.ctx, id) == nil {
				revived, e := t.revive()
				if e != nil {
					return e
				}
				if revived {
					t.warnedInput = false
					return nil
				}
			}
		}
		if t.credit != nil {
			t.credit.SkipOnInput(v.User, now)
		}
		var previous *uint64
		if v.User {
			previous = m.ClaimInputAuthority(id, t.connID)
		}
		t.input.Push(b, v.User, previous)
	case ResizeFrame:
		t.resize(&v.Cols, &v.Rows)
	case ClaimFrame:
		if t.canInput && m.HumanClaimSize(t.ctx, id, t.access.User.ID, t.access.Scoped, t.connID) == nil {
			if v.Cols != nil && v.Rows != nil {
				_ = m.HumanResize(t.ctx, id, t.access.User.ID, t.access.Scoped, *v.Cols, *v.Rows)
			}
		}
	case PauseFrame:
		t.flow.Pause(now)
	case ResumeFrame:
		if t.flow.Resume() {
			return t.resume()
		}
	case ScrollbackFrame:
		t.history = requestedHistory(v.Lines)
		t.resize(v.Cols, v.Rows)
		if e := t.grid(); e != nil {
			return e
		}
		return t.snapshot()
	case ResyncFrame:
		t.history = requestedHistory(v.Lines)
		t.resize(v.Cols, v.Rows)
		if e := t.grid(); e != nil {
			return e
		}
		t.flow.Resume()
		if t.handle != nil && t.output != nil {
			return t.snapshot()
		}
	case CreditFrame:
		t.binary = v.BinarySnapshots
		gate := NewCreditGate(v.Window)
		if e := t.text(gate.GrantFrame()); e != nil {
			return e
		}
		t.credit = gate
	case AckFrame:
		if t.credit != nil {
			return t.step(t.credit.Ack(v.Bytes, now))
		}
	case ProbeFrame:
		var echo *pty.EchoStats
		if t.handle != nil {
			v := t.handle.EchoStats()
			echo = &v
		}
		return t.json(map[string]any{"type": "probe_ack", "id": v.ID, "echo": echo})
	case SearchFrame:
		if strings.TrimSpace(v.Query) == "" {
			return nil
		}
		var matches []SearchMatch
		if t.handle != nil {
			hits, e := terminalWork(t.ctx, func() []pty.SearchHit { return t.handle.Search(v.Query, 200) })
			if e != nil && !errors.Is(e, errTerminalWorkPanic) {
				return e
			}
			for _, hit := range hits {
				matches = append(matches, SearchMatch{Line: hit.LineIndex, Text: hit.Text})
			}
		}
		return t.text(searchResultFrame(v.Query, matches))
	}
	return nil
}
func (h *Terminal) serveTerminal(parent context.Context, socket *ws.Conn, a TerminalAccess, view bool) {
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	defer func() { cancel(); socket.Close(); workers.Wait() }()
	m := h.config.Manager
	id := a.Session.ID
	attach := m.Attach(id)
	defer attach.Close()
	current, e := m.Get(ctx, id)
	if e != nil {
		return
	}
	allowed, e := a.Check(ctx, current)
	if e != nil {
		return
	}
	canInput := a.CanInput && allowed
	if resumeOnAttach(canInput, view) {
		_ = m.EnsureLive(ctx, id)
	}
	status := a.Session.Status
	if s, e := m.Get(ctx, id); e == nil {
		status = s.Status
	}
	t := &terminalConn{host: h, ctx: ctx, socket: socket, access: a, connID: attach.ConnID(), view: view, canInput: canInput, history: 4000}
	defer t.stopHandle()
	if t.json(map[string]any{"type": "status", "status": status}) != nil {
		return
	}
	grid := m.GridWatch(id)
	defer grid.Close()
	if t.grid() != nil {
		return
	}
	if handle := m.LiveHandle(id); handle != nil {
		t.streams(handle, handle.Subscribe())
	}
	evict := m.EvictSignal(id)
	defer evict.Close()
	evicted := make(chan error, 1)
	workers.Add(1)
	go func() {
		defer workers.Done()
		e := evict.Recv(ctx)
		if !errors.Is(e, io.EOF) {
			select {
			case evicted <- e:
			case <-ctx.Done():
			}
		}
	}()
	gridChanges := make(chan struct{}, 1)
	workers.Add(1)
	go func() {
		defer workers.Done()
		for {
			if _, e := grid.Changed(ctx); e != nil {
				return
			}
			select {
			case gridChanges <- struct{}{}:
			case <-ctx.Done():
				return
			}
		}
	}()
	period := TerminalReauthInterval
	if h.config.ResourceBound(current) {
		period = TerminalResourceReauthInterval
	}
	reauth, e := h.config.Reauth.Subscribe(a, period)
	if e != nil {
		return
	}
	defer reauth.Close()
	t.canInput = t.canInput && reauth.Current()
	verdicts := make(chan terminalWatch, 1)
	workers.Add(1)
	go func() {
		defer workers.Done()
		for {
			v, e := reauth.Changed(ctx)
			if ctx.Err() != nil {
				return
			}
			publishTerminalWatch(verdicts, terminalWatch{v, e})
			if e != nil {
				return
			}
		}
	}()
	t.input = newTerminalInputQueue(parent, func(ctx context.Context, b []byte, user bool) error {
		return m.HumanInput(ctx, id, a.User.ID, a.Scoped, user, b)
	}, func(prev *uint64) { m.RevertInputAuthority(id, t.connID, prev) })
	defer func() { cancel(); t.input.Close() }()
	inbound := make(chan incomingFrame)
	var lastInbound atomic.Int64
	lastInbound.Store(time.Now().UnixNano())
	socket.SetReadLimit(64 * 1024 * 1024)
	socket.SetPongHandler(func(string) error { lastInbound.Store(time.Now().UnixNano()); return nil })
	socket.SetPingHandler(func(s string) error {
		lastInbound.Store(time.Now().UnixNano())
		return socket.WriteControl(ws.PongMessage, []byte(s), time.Now().Add(h.timings.send))
	})
	readPermit := make(chan struct{}, 1)
	workers.Add(1)
	go func() {
		defer workers.Done()
		for {
			select {
			case <-readPermit:
			case <-ctx.Done():
				return
			}
			k, b, e := socket.ReadMessage()
			lastInbound.Store(time.Now().UnixNano())
			select {
			case inbound <- incomingFrame{k, b, e}:
			case <-ctx.Done():
				return
			}
			if e != nil {
				return
			}
		}
	}()
	ping := time.NewTicker(h.timings.ping)
	defer ping.Stop()
	revive := time.NewTimer(0)
	defer revive.Stop()
	var timer *time.Timer
	var timerC <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	reading := false
	for {
		if !reading && t.input.Reading() {
			select {
			case readPermit <- struct{}{}:
				reading = true
			default:
			}
		}
		if timer != nil {
			timer.Stop()
		}
		var deadline *time.Time
		if at := t.flow.Deadline(); at != nil {
			deadline = at
		}
		if t.credit != nil {
			if at := t.credit.StallDeadline(); at != nil && (deadline == nil || at.Before(*deadline)) {
				deadline = at
			}
		}
		timerC = nil
		if deadline != nil {
			if timer == nil {
				timer = time.NewTimer(time.Until(*deadline))
			} else {
				timer.Reset(time.Until(*deadline))
			}
			timerC = timer.C
		}
		var reviveC <-chan time.Time
		if t.exit == nil || t.out == nil {
			reviveC = revive.C
		}
		out := t.out
		if t.flow.IsPaused() {
			out = nil
		}
		select {
		case <-ctx.Done():
			return
		case update := <-verdicts:
			if update.err != nil {
				t.input.Revoke()
				_ = t.send(ws.CloseMessage, nil)
				return
			}
			t.canInput = t.canInput && update.allowed
			if !t.canInput {
				t.input.Revoke()
			}
		case e := <-t.input.Results():
			if e == nil {
				t.warnedInput = false
			} else if !t.warnedInput {
				t.warnedInput = true
				if t.json(map[string]any{"type": "error", "code": "input_failed", "message": e.Error()}) != nil {
					return
				}
			}
		case <-t.input.Capacity():
			t.input.Flush()
		case <-timerC:
			now := time.Now()
			if at := t.flow.Deadline(); at != nil && !now.Before(*at) {
				t.flow.Resume()
				if t.resume() != nil {
					return
				}
			}
			if t.credit != nil {
				if at := t.credit.StallDeadline(); at != nil && !now.Before(*at) {
					t.credit.Forgive()
				}
			}
		case chunk := <-out:
			t.delivered++
			if chunk.err == nil {
				step := CreditStep{Kind: CreditSend, Data: chunk.data}
				if t.credit != nil {
					step = t.credit.Push(chunk.data, time.Now())
				}
				if t.step(step) != nil {
					return
				}
			} else if errors.Is(chunk.err, io.EOF) {
				t.out = nil
			} else {
				var lag *pty.LaggedError
				if errors.As(chunk.err, &lag) && t.snapshot() != nil {
					return
				}
			}
		case <-gridChanges:
			if t.grid() != nil {
				return
			}
		case code := <-t.exit:
			t.exit = nil
			if t.json(map[string]any{"type": "exit", "code": code}) != nil {
				return
			}
		case <-ping.C:
			if !t.input.Reading() {
				lastInbound.Store(time.Now().UnixNano())
			} else if time.Since(time.Unix(0, lastInbound.Load())) > h.timings.inbound {
				return
			}
			if t.send(ws.PingMessage, nil) != nil {
				return
			}
		case <-reviveC:
			if _, e := t.revive(); e != nil {
				return
			}
			revive.Reset(h.revive)
		case <-evicted:
			t.input.Revoke()
			_ = t.text(`{"type":"terminated"}`)
			return
		case message := <-inbound:
			reading = false
			if message.err != nil {
				return
			}
			if message.kind == ws.TextMessage {
				if !utf8.Valid(message.data) {
					return
				}
				frame, e := ParseClientFrame(message.data)
				if e == nil && t.frame(frame) != nil {
					return
				}
			}
		}
	}
}
