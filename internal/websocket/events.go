// Package websocket implements the source root-mounted WebSocket transports.
package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	ws "github.com/gorilla/websocket"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
)

const BearerSubprotocol = "otto-bearer"
const CloseAuthRevoked = 4401
const MaxClientFrame = 64 * 1024

type Authenticator interface {
	Authenticate(context.Context, string) (auth.Context, error)
}
type RoleChecker interface {
	Check(context.Context, identity.User, string, auth.Role) error
}
type SessionOwners interface {
	SessionOwner(context.Context, string) (*string, error)
}

// UIBridge is the real per-connection UI dispatcher, separate from broadcast
// events. Without one the transport makes no UI-control acknowledgements.
type UIBridge interface {
	Register(context.Context, string) (UIConnection, error)
}
type UIConnection interface {
	Frames() <-chan string
	OnClientFrame(string)
	Unregister()
}

type EventsConfig struct {
	Authenticator        Authenticator
	Roles                RoleChecker
	Owners               SessionOwners
	Bus                  *events.Bus
	BootID               string
	RevocationGeneration func() uint64
	UIBridge             UIBridge
}
type socketTimings struct{ ping, inbound, send, revokePoll, reauth time.Duration }
type Events struct {
	config   EventsConfig
	timings  socketTimings
	mu       sync.Mutex
	leases   map[*eventLease]struct{}
	handlers sync.WaitGroup
	closed   bool
}

func NewEvents(config EventsConfig) (*Events, error) {
	if config.Authenticator == nil || config.Roles == nil || config.Owners == nil || config.Bus == nil || config.BootID == "" {
		return nil, fmt.Errorf("events transport requires authenticator, roles, session owners, bus and boot ID")
	}
	if config.RevocationGeneration == nil {
		config.RevocationGeneration = auth.RevocationGeneration
	}
	return &Events{config: config, timings: socketTimings{30 * time.Second, 60 * time.Second, 10 * time.Second, time.Second, 60 * time.Second}, leases: map[*eventLease]struct{}{}}, nil
}

// TokenFromSubprotocol preserves the source's first-header/first-two-items
// grammar; extra items are ignored and query credentials never participate.
func TokenFromSubprotocol(headers http.Header) (string, bool) {
	raw := headers.Get("Sec-WebSocket-Protocol")
	// http::HeaderValue::to_str accepts visible ASCII and HTAB only.
	for i := 0; i < len(raw); i++ {
		if (raw[i] < 0x20 && raw[i] != '\t') || raw[i] >= 0x7f {
			return "", false
		}
	}

	parts := strings.Split(raw, ",")
	if len(parts) < 2 || strings.TrimSpace(parts[0]) != BearerSubprotocol {
		return "", false
	}
	token := strings.TrimSpace(parts[1])
	return token, token != ""
}
func writeProblem(w http.ResponseWriter, e error) {
	status, p := core.AsProblem(e)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(p)
}
func (h *Events) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	lease, ok := h.admit(r.Context())
	if !ok {
		_, problem := core.AsProblem(core.Error{Kind: core.Internal, Detail: "events transport closed"})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(503)
		_ = json.NewEncoder(w).Encode(problem)
		return
	}
	defer h.release(lease)
	r = r.WithContext(lease.ctx)
	if !checkUpgrade(w, r) {
		return
	}
	token, ok := TokenFromSubprotocol(r.Header)
	if !ok {
		writeProblem(w, core.Error{Kind: core.Unauthorized})
		return
	}
	generation := h.config.RevocationGeneration()
	resolved, e := h.config.Authenticator.Authenticate(r.Context(), token)
	if e != nil {
		writeProblem(w, core.Error{Kind: core.Unauthorized})
		return
	}
	if resolved.IsScoped() {
		writeProblem(w, core.Error{Kind: core.Forbidden, Detail: "share-scoped tokens cannot subscribe to the event stream"})
		return
	}
	if resolved.MCPOnly {
		writeProblem(w, core.Error{Kind: core.Forbidden, Detail: "an mcp-restricted token cannot use this endpoint"})
		return
	}
	conn, e := upgradeSocket(w, r, func(raw net.Conn) bool { return h.bind(lease, raw) })
	if e != nil {
		return
	}
	defer conn.Close()
	human := resolved.ManagedSessionID == nil && resolved.MCPSessionID == nil && !resolved.MCPOnly && !resolved.IsScoped()
	h.serve(r.Context(), conn, resolved.EffectiveUser, human, token, generation)
}

type incomingFrame struct {
	kind int
	data []byte
	err  error
}
type busResult struct {
	item events.Item
	err  error
}

func (h *Events) serve(parent context.Context, conn *ws.Conn, user identity.User, human bool, token string, generation uint64) {
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	defer func() { cancel(); _ = conn.Close(); workers.Wait() }()
	subscription := h.config.Bus.SubscribeSocket()
	defer subscription.Close()
	var ui UIConnection
	var uiFrames <-chan string
	if human && h.config.UIBridge != nil {
		var e error
		ui, e = h.config.UIBridge.Register(ctx, user.ID)
		if e != nil {
			return
		}
		if ui == nil {
			return
		}
		defer ui.Unregister()
		uiFrames = ui.Frames()
	}
	var inbound atomic.Int64
	start := time.Now()
	inbound.Store(0)
	touch := func() { inbound.Store(int64(time.Since(start))) }
	conn.SetReadLimit(MaxClientFrame)
	conn.SetPingHandler(func(data string) error {
		touch()
		return conn.WriteControl(ws.PongMessage, []byte(data), time.Now().Add(h.timings.send))
	})
	conn.SetPongHandler(func(string) error { touch(); return nil })
	conn.SetCloseHandler(func(code int, text string) error {
		touch()
		return conn.WriteControl(ws.CloseMessage, ws.FormatCloseMessage(code, ""), time.Now().Add(h.timings.send))
	})
	incoming := make(chan incomingFrame, 1)
	workers.Add(1)
	go func() {
		defer workers.Done()
		for {
			kind, data, e := conn.ReadMessage()
			if e == nil {
				touch()
				if kind == ws.TextMessage && !utf8.Valid(data) {
					e = fmt.Errorf("invalid UTF-8 text frame")
					_ = conn.WriteControl(ws.CloseMessage, ws.FormatCloseMessage(ws.CloseInvalidFramePayloadData, ""), time.Now().Add(h.timings.send))
				}
			}
			select {
			case incoming <- incomingFrame{kind, data, e}:
			case <-ctx.Done():
				return
			}
			if e != nil {
				return
			}
		}
	}()
	busFrames := make(chan busResult)
	workers.Add(1)
	go func() {
		defer workers.Done()
		for {
			item, e := subscription.Recv(ctx)
			select {
			case busFrames <- busResult{item, e}:
			case <-ctx.Done():
				return
			}
			if e != nil {
				var lag *events.LaggedError
				if !errors.As(e, &lag) {
					return
				}
			}
		}
	}()
	ping := time.NewTicker(h.timings.ping)
	defer ping.Stop()
	beat := time.NewTicker(h.timings.revokePoll)
	defer beat.Stop()
	lastCheck := time.Now()
	cache := newAuthCaches(lastCheck)
	var topics map[string]bool
	paceBytes := 0
	send := func(kind int, data []byte) bool {
		if conn.SetWriteDeadline(time.Now().Add(h.timings.send)) != nil {
			return false
		}
		return conn.WriteMessage(kind, data) == nil
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			current := h.config.RevocationGeneration()
			if current == generation && time.Since(lastCheck) < h.timings.reauth {
				continue
			}
			resolved, e := h.config.Authenticator.Authenticate(ctx, token)
			if e != nil {
				var domain core.Error
				if errors.As(e, &domain) && domain.Kind == core.Internal {
					continue
				}
			}
			authorized := e == nil && resolved.EffectiveUser.ID == user.ID && !resolved.IsScoped()
			generation = current
			lastCheck = time.Now()
			if !authorized {
				send(ws.CloseMessage, ws.FormatCloseMessage(CloseAuthRevoked, "credential revoked"))
				return
			}
		case result := <-busFrames:
			if result.err != nil {
				var lag *events.LaggedError
				if errors.As(result.err, &lag) {
					if !send(ws.TextMessage, []byte(events.ResyncFrame(lag.Skipped))) {
						return
					}
					continue
				}
				return
			}
			if result.item.Frame == nil {
				if result.item.Skipped > 0 && !send(ws.TextMessage, []byte(events.ResyncFrame(result.item.Skipped))) {
					return
				}
				continue
			}
			frame := result.item.Frame
			if topics != nil && !topics[frame.TypeName()] {
				continue
			}
			cache.expire(time.Now())
			scope, known := frameScope(frame)
			ok := allowedScope(ctx, h.config, user, scope, known, cache)
			// Forget after authorization so the owner receives its removal.
			if frame.TypeName() == "session_removed" {
				delete(cache.owner, scope.session)
			}
			if !ok {
				continue
			}
			text, e := frame.Text()
			if e != nil {
				continue
			}
			if !send(ws.TextMessage, []byte(text)) {
				return
			}
			paceBytes += len(text)
			if paceBytes >= 64*1024 {
				runtime.Gosched()
				paceBytes = 0
			}
		case <-ping.C:
			if time.Since(start)-time.Duration(inbound.Load()) > h.timings.inbound {
				return
			}
			if !send(ws.PingMessage, nil) {
				return
			}
		case text, open := <-uiFrames:
			if !open {
				return
			}
			if !send(ws.TextMessage, []byte(text)) {
				return
			}
		case frame := <-incoming:
			if frame.err != nil {
				return
			}
			if frame.kind != ws.TextMessage {
				continue
			}
			if filter, ok := parseSubscribe(string(frame.data)); ok {
				topics = filter
				if !send(ws.TextMessage, []byte(subscribeAck(topics, h.config.BootID))) {
					return
				}
				continue
			}
			if ui != nil {
				ui.OnClientFrame(string(frame.data))
			}
		}
	}
}
