package sessionhttp

import (
	"context"
	"encoding/base64"
	"errors"
	ws "github.com/gorilla/websocket"
	"net/http"
	"net/url"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/pty"
	"otto/internal/rooms/capability"
	"otto/internal/rooms/session"
	"otto/internal/telemetryrequest"
	sourcews "otto/internal/websocket"
	"time"
	"unicode/utf8"
)

func (s *Server) terminalRoute(w http.ResponseWriter, r *http.Request) bool {
	params, ok := match(r.URL.EscapedPath(), "/ws/rooms/{id}/terminal")
	if !ok {
		return false
	}
	telemetryrequest.SelectedRoute(r, "/ws/rooms/{id}/terminal")
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(405)
		return true
	}
	id, e := url.PathUnescape(params["id"])
	if e != nil || !utf8.ValidString(id) {
		httpjson.Text(w, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
		return true
	}
	if !sourcews.CheckUpgrade(w, r) {
		return true
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return true
	}
	token, e := session.SocketToken(r.Header)
	if e != nil {
		problem(w, r, e)
		return true
	}
	member, e := s.o.Service.Registry().Authenticate(id, token)
	if e != nil {
		problem(w, r, e)
		return true
	}
	ticket, e := s.o.Service.PrepareTerminal(r.Context(), id, member)
	if e != nil {
		problem(w, r, e)
		return true
	}
	conn, release, e := s.upgrade(w, r)
	if e != nil {
		return true
	}
	defer release()
	s.runTerminal(conn, ticket)
	return true
}

type terminalView struct {
	conn                            *ws.Conn
	lease                           *session.TerminalLease
	ctx                             context.Context
	output                          *pty.OutputSubscription
	notices                         *session.Subscription
	incoming                        <-chan wireFrame
	exit                            <-chan struct{}
	credit                          *sourcews.CreditGate
	flow                            session.FlowGate
	recovery                        session.ResyncQueue
	frameRate, ackRate, historyRate capability.Bucket
	tick                            *time.Timer
	nextTick                        time.Time
}

func (t *terminalView) snapshot(lines uint64) error {
	replay := t.lease.Snapshot(lines)
	if t.output != nil {
		t.output.Close()
	}
	t.output = replay.Output
	if t.credit != nil {
		t.credit.Superseded()
	}
	value := orderedjson.New()
	value.Set("type", "scrollback")
	value.Set("data", base64.StdEncoding.EncodeToString(replay.Data))
	value.Set("cols", replay.Cols)
	value.Set("rows", replay.Rows)
	value.Set("epoch", t.lease.Epoch())
	raw, e := orderedjson.Marshal(value)
	if e != nil {
		return e
	}
	return sendFrame(t.conn, ws.TextMessage, raw)
}
func (t *terminalView) creditStep(step sourcews.CreditStep) error {
	switch step.Kind {
	case sourcews.CreditSend:
		return sendFrame(t.conn, ws.BinaryMessage, step.Data)
	case sourcews.CreditResync:
		return t.snapshot(10000)
	}
	return nil
}
func (s *Server) runTerminal(conn *ws.Conn, ticket *session.TerminalTicket) {
	lease, e := ticket.Begin(s.ctx)
	if e != nil {
		return
	}
	defer lease.Close()
	if !lease.Valid() {
		return
	}
	ctx, cancel := context.WithCancel(lease.Context())
	defer cancel()
	output := lease.Subscribe()
	notices := lease.Notices()
	defer notices.Close()
	exitDone := make(chan struct{})
	go func() { defer close(exitDone); lease.WaitExit(ctx) }()
	incoming, readerDone := readFrames(ctx, conn)
	now := time.Now()
	view := terminalView{conn: conn, lease: lease, ctx: ctx, output: output, notices: notices, incoming: incoming, exit: exitDone, frameRate: capability.NewBucket(now, 120), ackRate: capability.NewBucket(now, session.AckBurst), historyRate: capability.NewBucket(now, 2), tick: time.NewTimer(0), nextTick: now}
	defer func() {
		cancel()
		_ = conn.Close()
		view.output.Close()
		view.tick.Stop()
		<-readerDone
		<-exitDone
	}()
	status := orderedjson.New()
	status.Set("type", "status")
	status.Set("status", "running")
	status.Set("epoch", lease.Epoch())
	raw, _ := orderedjson.Marshal(status)
	if sendFrame(conn, ws.TextMessage, raw) != nil || !lease.Valid() || lease.HasExited() || view.snapshot(10000) != nil {
		return
	}
	for view.step() {
	}
	_ = sendEvent(conn, session.Event{Type: "ended", Reason: "Terminal sharing ended"})
}
func deadline(at *time.Time) (<-chan time.Time, func()) {
	if at == nil {
		return nil, func() {}
	}
	timer := time.NewTimer(max(time.Until(*at), 0))
	return timer.C, func() { timer.Stop() }
}
func (t *terminalView) step() bool {
	recoveryAt := t.recovery.Deadline()
	recovery, stopRecovery := deadline(recoveryAt)
	defer stopRecovery()
	var flowAt *time.Time
	if recoveryAt == nil {
		flowAt = t.flow.Deadline()
	}
	flow, stopFlow := deadline(flowAt)
	defer stopFlow()
	var creditAt *time.Time
	if t.credit != nil {
		creditAt = t.credit.StallDeadline()
	}
	stall, stopStall := deadline(creditAt)
	defer stopStall()
	var output <-chan struct{}
	if t.flow.Deadline() == nil && recoveryAt == nil {
		output = t.output.Ready()
	}
	select {
	case <-t.ctx.Done():
		return false
	case <-recovery:
		if !t.lease.Valid() {
			return false
		}
		if lines, ready := t.recovery.TakeReady(time.Now()); ready {
			return t.snapshot(lines) == nil
		}
		return true
	case <-flow:
		if !t.lease.Valid() {
			return false
		}
		return !t.flow.Resume(t.output) || t.snapshot(10000) == nil
	case <-stall:
		if t.credit != nil {
			t.credit.Forgive()
		}
		return true
	case <-output:
		if !t.lease.Valid() {
			return false
		}
		chunk, e := t.output.TryRecv()
		if errors.Is(e, pty.ErrOutputEmpty) {
			return true
		}
		if e != nil {
			var lag *pty.LaggedError
			if errors.As(e, &lag) {
				return t.snapshot(10000) == nil
			}
			return false
		}
		step := sourcews.CreditStep{Kind: sourcews.CreditSend, Data: chunk}
		if t.credit != nil {
			step = t.credit.Push(chunk, time.Now())
		}
		return t.creditStep(step) == nil
	case wire := <-t.incoming:
		return t.frame(wire)
	case <-t.notices.Ready():
		_, e := t.notices.TryRecv()
		if errors.Is(e, session.ErrEmpty) {
			return true
		}
		return t.lease.Valid()
	case <-t.exit:
		return false
	case <-t.tick.C:
		if !t.lease.Current() {
			return false
		}
		t.nextTick = t.nextTick.Add(time.Second)
		t.tick.Reset(max(time.Until(t.nextTick), 0))
		return true
	}
}
func (t *terminalView) frame(wire wireFrame) bool {
	var parsed session.TerminalFrame
	var parseError error
	hasText := wire.err == nil && wire.kind == ws.TextMessage && utf8.Valid(wire.raw)
	if hasText {
		parsed, parseError = session.DecodeTerminalFrame(wire.raw)
	}
	now := time.Now()
	if hasText && parseError == nil && parsed.Type == "ack" {
		if t.ackRate.TakeAt(now, session.AckRate, session.AckBurst, session.RateLimited) != nil {
			return false
		}
		return t.credit == nil || t.creditStep(t.credit.Ack(parsed.Bytes, now)) == nil
	}
	if t.frameRate.TakeAt(now, 60, 120, session.RateLimited) != nil || !t.lease.Valid() {
		return false
	}
	if wire.err != nil {
		return false
	}
	if !hasText {
		switch wire.kind {
		case ws.PingMessage:
			return sendFrame(t.conn, ws.PongMessage, wire.raw) == nil
		case ws.PongMessage:
			return true
		}
		return false
	}
	if parseError != nil {
		_ = sendEvent(t.conn, session.Event{Type: "error", Code: "invalid", Message: "Invalid room terminal frame"})
		return true
	}
	if !t.lease.Valid() {
		return false
	}
	var e error
	switch parsed.Type {
	case "input":
		var bytes []byte
		bytes, e = session.DecodeInput(parsed.Data)
		if e == nil {
			if t.credit != nil {
				t.credit.SkipOnInput(true, now)
			}
			e = t.lease.Input(t.ctx, parsed.GrantEpoch, bytes)
		}
	case "resize":
		e = t.lease.Resize(t.ctx, parsed.GrantEpoch, parsed.Cols, parsed.Rows)
	case "scrollback", "snapshot":
		if e = t.historyRate.TakeAt(now, 1, 2, session.RateLimited); e == nil {
			lines := uint64(10000)
			if parsed.Type == "snapshot" {
				lines = 0
			} else if parsed.Lines != nil {
				lines = *parsed.Lines
			}
			e = t.snapshot(lines)
		}
	case "resync":
		t.flow.Resume(t.output)
		lines := uint64(10000)
		if parsed.Lines != nil {
			lines = *parsed.Lines
		}
		t.recovery.Request(lines, now)
		if ready, ok := t.recovery.TakeReady(now); ok {
			e = t.snapshot(ready)
		}
	case "pause":
		t.flow.Pause(now)
	case "resume":
		if t.flow.Resume(t.output) && t.recovery.Deadline() == nil {
			e = t.snapshot(10000)
		}
	case "credit":
		gate := sourcews.NewCreditGate(parsed.Window)
		e = sendFrame(t.conn, ws.TextMessage, []byte(gate.GrantFrame()))
		t.credit = gate
	}
	if e != nil {
		return sendEvent(t.conn, errorEvent(e)) == nil
	}
	return true
}
