package uibridge

import (
	"context"
	"fmt"
	"otto/internal/core"
	"otto/internal/mcp/valuejson"
	"otto/internal/orderedjson"
	"otto/internal/sessionmodel"
	"otto/internal/websocket"
	"strings"
	"sync"
	"time"
)

// BootRestore is a copy of the actual successful boot recovery summary. Nil
// means recovery has not published a summary, including its source error path.
type BootRestore struct {
	KeptRunning uint64 `json:"kept_running"`
	Suspended   uint64 `json:"suspended"`
}
type Options struct {
	BootID      string
	BootRestore func() *BootRestore
}
type UIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e UIError) Error() string { return e.Code + ": " + e.Message }

type ReplyError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
type Reply struct {
	OK     bool        `json:"ok"`
	Result any         `json:"result"`
	Error  *ReplyError `json:"error"`
}
type outcome struct {
	value any
	err   error
}
type pending struct {
	sessionID, userID, connID string
	dispatched, deadline      time.Time
	note                      string
	hasNote                   bool
	out                       chan outcome
}
type document struct {
	userID string
	frames chan string
	info   *DocInfo
}
type Bridge struct {
	mu              sync.Mutex
	docs            map[string]*document
	pending         map[string]*pending
	lastRequest     map[string]time.Time
	seq             uint64
	presence, grant chan struct{}
	options         Options
}

func New(options Options) (*Bridge, error) {
	if options.BootID == "" || options.BootRestore == nil {
		return nil, fmt.Errorf("UI bridge requires actual boot id and recovery snapshot callback")
	}
	return &Bridge{docs: map[string]*document{}, pending: map[string]*pending{}, lastRequest: map[string]time.Time{}, seq: 1, presence: make(chan struct{}), grant: make(chan struct{}), options: options}, nil
}

type connection struct {
	bridge *Bridge
	id     string
	frames <-chan string
}

func (c *connection) Frames() <-chan string     { return c.frames }
func (c *connection) OnClientFrame(text string) { c.bridge.onClientFrame(c.id, text) }
func (c *connection) Unregister()               { c.bridge.unregister(c.id) }

// Register receives the authenticated human's identity from the events socket.
// The frame's client/window fields never select that owner or grant authority.
func (b *Bridge) Register(_ context.Context, user string) (websocket.UIConnection, error) {
	id := core.NewID()
	frames := make(chan string, 64)
	b.mu.Lock()
	b.docs[id] = &document{userID: user, frames: frames}
	b.mu.Unlock()
	return &connection{bridge: b, id: id, frames: frames}, nil
}
func cloneDoc(d DocInfo) DocInfo {
	out := d
	if d.HostWindowID != nil {
		host := *d.HostWindowID
		out.HostWindowID = &host
	}
	out.Capabilities = map[string]bool{}
	for k, v := range d.Capabilities {
		out.Capabilities[k] = v
	}
	return out
}
func (b *Bridge) Docs() []DocInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	docs := []DocInfo{}
	for _, d := range b.docs {
		if d.info != nil {
			docs = append(docs, cloneDoc(*d.info))
		}
	}
	return docs
}
func (b *Bridge) UserHasDocs(user string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, d := range b.docs {
		if d.userID == user && d.info != nil {
			return true
		}
	}
	return false
}
func wire(v any) string {
	raw, e := valuejson.Marshal(v)
	if e != nil {
		panic("invalid internal UI JSON: " + e.Error())
	}
	return string(raw)
}
func (b *Bridge) sendLocked(id, frame string) bool {
	d := b.docs[id]
	if d == nil {
		return false
	}
	select {
	case d.frames <- frame:
		return true
	default:
		return false
	}
}
func (b *Bridge) onClientFrame(id, text string) {
	f := ParseClientFrame(text)
	if f == nil {
		return
	}
	var restore *BootRestore
	if f.Type == "hello" {
		if snapshot := b.options.BootRestore(); snapshot != nil {
			copy := *snapshot
			restore = &copy
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	activity := b.seq
	b.seq++
	d := b.docs[id]
	if d == nil {
		return
	}
	switch f.Type {
	case "hello":
		caps := map[string]bool{}
		for _, c := range f.Capabilities {
			caps[c] = true
		}
		host := f.HostWindowID
		if host != nil && *host == "" {
			host = nil
		}
		d.info = &DocInfo{ConnID: id, UserID: d.userID, ClientID: f.ClientID, WindowID: f.WindowID, Pane: f.Pane, HostWindowID: host, Route: f.Route, Module: f.Module, Focused: f.Focused, Visible: f.Visible, Capabilities: caps, Activity: activity}
		b.sendLocked(id, wire(map[string]any{"type": "hello_ack", "conn_id": id, "boot_id": b.options.BootID, "boot_restore": restore}))
	case "presence":
		if d.info != nil {
			d.info.Route = f.Route
			d.info.Module = f.Module
			d.info.Focused = f.Focused
			d.info.Visible = f.Visible
			d.info.Activity = activity
		}
	}
	close(b.presence)
	b.presence = make(chan struct{})
}
func (b *Bridge) unregister(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if d := b.docs[id]; d != nil {
		delete(b.docs, id)
		close(d.frames)
	}
	for key, p := range b.pending {
		if p.connID == id {
			delete(b.pending, key)
			p.out <- outcome{err: UIError{Code: "no_ui_client", Message: "the Otto window running this command was closed"}}
		}
	}
	close(b.presence)
	b.presence = make(chan struct{})
}
func (b *Bridge) sendCommand(conn string, session sessionmodel.Session, command string, args any, budget time.Duration) (string, <-chan outcome, error) {
	id := core.NewID()
	now := time.Now()
	p := &pending{sessionID: session.ID, userID: session.CreatedBy, connID: conn, dispatched: now, deadline: now.Add(budget), out: make(chan outcome, 1)}
	frame := wire(map[string]any{"type": "ui_command", "id": id, "session_id": session.ID, "agent": map[string]any{"session_id": session.ID, "title": session.Title, "provider": session.Provider}, "command": command, "args": args, "deadline_ms": uint64(budget.Milliseconds())})
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pending[id] = p
	if !b.sendLocked(conn, frame) {
		delete(b.pending, id)
		return "", nil, UIError{Code: "no_ui_client", Message: "the Otto window could not be reached (it closed or is not responding)"}
	}
	return id, p.out, nil
}
func (b *Bridge) cancelLocked(id, reason string, err *UIError) {
	p := b.pending[id]
	if p == nil {
		return
	}
	delete(b.pending, id)
	b.sendLocked(p.connID, wire(map[string]any{"type": "ui_command_cancel", "id": id, "reason": reason}))
	if err != nil {
		p.out <- outcome{err: *err}
	} else {
		close(p.out)
	}
}
func (b *Bridge) CancelSession(sessionID, reason string, err UIError) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, p := range b.pending {
		if p.sessionID == sessionID {
			b.cancelLocked(id, reason, &err)
		}
	}
}
func (b *Bridge) authorizeLocked(id, user string, conn *string) (*pending, error) {
	p := b.pending[id]
	if p == nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "ui command (finished, cancelled or unknown)"}
	}
	if p.userID != user {
		return nil, core.Error{Kind: core.Forbidden, Detail: "this UI command belongs to another user"}
	}
	if conn == nil || *conn != p.connID {
		return nil, core.Error{Kind: core.Forbidden, Detail: "this UI command was sent to a different Otto window (X-Otto-Ui-Conn)"}
	}
	return p, nil
}
func takeChars(s string, n int) string {
	for at := range s {
		if n == 0 {
			return s[:at]
		}
		n--
	}
	return s
}
func (b *Bridge) Complete(id, user string, conn *string, reply Reply) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, e := b.authorizeLocked(id, user, conn)
	if e != nil {
		return e
	}
	delete(b.pending, id)
	out := outcome{value: orderedjson.Clone(reply.Result)}
	if !reply.OK {
		reported := ReplyError{}
		if reply.Error != nil {
			reported = *reply.Error
		}
		message := reported.Message
		if stringsTrimEmpty(message) {
			message = "the Otto window reported a failure"
		} else {
			message = takeChars(message, 2000)
		}
		out = outcome{err: UIError{Code: NormalizeCode(reported.Code), Message: message}}
	}
	p.out <- out
	return nil
}
func (b *Bridge) Progress(id, user string, conn *string, note string, awaitingHuman bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, e := b.authorizeLocked(id, user, conn)
	if e != nil {
		return e
	}
	note = takeChars(note, 500)
	if !stringsTrimEmpty(note) {
		p.note = note
		p.hasNote = true
	}
	if awaitingHuman {
		p.deadline = ExtendedDeadline(time.Now(), p.dispatched, p.deadline)
	}
	return nil
}
func (b *Bridge) awaitOutcome(ctx context.Context, id string, rx <-chan outcome) (any, error) {
	for {
		b.mu.Lock()
		p := b.pending[id]
		deadline := time.Now().Add(time.Second)
		if p != nil {
			deadline = p.deadline
		}
		b.mu.Unlock()
		timer := time.NewTimer(time.Until(deadline))
		select {
		case out, ok := <-rx:
			timer.Stop()
			if !ok {
				return nil, UIError{Code: "failed", Message: "the command was dropped"}
			}
			return out.value, out.err
		case <-ctx.Done():
			timer.Stop()
			b.mu.Lock()
			b.cancelLocked(id, "caller_gone", nil)
			b.mu.Unlock()
			return nil, ctx.Err()
		case <-timer.C:
			b.mu.Lock()
			p = b.pending[id]
			if p != nil && !p.deadline.After(time.Now()) {
				message := "the Otto window did not finish the command in time"
				if p.hasNote {
					message += " (last progress: " + p.note + ")"
				}
				b.cancelLocked(id, "timeout", nil)
				b.mu.Unlock()
				return nil, UIError{Code: "timeout", Message: message}
			}
			if p != nil {
				b.mu.Unlock()
				continue
			}
			b.mu.Unlock()
			// The source permits a completed/cancelled sender one second to publish.
			select {
			case out, ok := <-rx:
				if ok {
					return out.value, out.err
				}
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
			return nil, UIError{Code: "failed", Message: "the command was dropped"}
		}
	}
}
func (b *Bridge) Dispatch(ctx context.Context, conn string, session sessionmodel.Session, command string, args any, budget time.Duration) (any, error) {
	id, rx, e := b.sendCommand(conn, session, command, args, budget)
	if e != nil {
		return nil, e
	}
	return b.awaitOutcome(ctx, id, rx)
}
func (b *Bridge) GrantChanged() {
	b.mu.Lock()
	defer b.mu.Unlock()
	close(b.grant)
	b.grant = make(chan struct{})
}
func (b *Bridge) ShouldRequest(session string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if at, ok := b.lastRequest[session]; ok && now.Sub(at) < 10*time.Second {
		return false
	}
	b.lastRequest[session] = now
	return true
}
func stringsTrimEmpty(s string) bool { return len(strings.TrimSpace(s)) == 0 }
