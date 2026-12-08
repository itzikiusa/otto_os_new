package browserhttp

import (
	"context"
	"encoding/json"
	ws "github.com/gorilla/websocket"
	"net"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/browserlive"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/sessionsrepo"
	framews "otto/internal/websocket"
	"sync"
	"time"
	"unicode/utf8"
)

type ViewerGrant uint8

const (
	ViewerDenied ViewerGrant = iota
	ViewerWatch
	ViewerDrive
)

func ViewerGrantFor(restricted, visible bool, cap access.Capability, workspaceEditor bool) ViewerGrant {
	if restricted || !visible || cap < access.View {
		return ViewerDenied
	}
	if cap >= access.Edit && workspaceEditor {
		return ViewerDrive
	}
	return ViewerWatch
}
func (h *LiveHandler) grantFor(ctx context.Context, token string, session LiveSession) (ViewerGrant, *identity.User) {
	a, e := h.o.Authenticator.Authenticate(ctx, token)
	if e != nil {
		return ViewerDenied, nil
	}
	i := session.Info()
	visible := h.canSee(ctx, a.EffectiveUser, i)
	cap, e := h.grants.CapabilityOf(ctx, a.EffectiveUser, access.Browser)
	if e != nil {
		cap = access.None
	}
	editor := h.roles.Check(ctx, a.EffectiveUser, i.WorkspaceID, auth.Editor) == nil
	user := a.EffectiveUser
	return ViewerGrantFor(a.IsScoped() || a.MCPOnly, visible, cap, editor), &user
}
func (h *LiveHandler) rootLiveGate(ctx context.Context, a auth.Context) error {
	id := a.ManagedSessionID
	if id == nil {
		id = a.MCPSessionID
	}
	if id == nil {
		return nil
	}
	row, e := sessionsrepo.New(h.o.Store).Get(ctx, *id)
	var meta any
	if e == nil {
		e = json.Unmarshal(row.Meta, &meta)
	}
	if e != nil || agentpolicy.MetaIsReadOnly(meta) {
		return forbidden("this agent session is read-only: it may read but not change anything")
	}
	return nil
}
func (h *LiveHandler) serveWS(w http.ResponseWriter, r *http.Request, l *liveLease) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(405)
		return
	}
	if !framews.CheckUpgrade(w, r) {
		return
	}
	params, _ := match("/ws/browser/{tab_id}/live", r.URL.EscapedPath())
	tabID := params["tab_id"]
	if !utf8.ValidString(tabID) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `tab_id`")
		return
	}
	token, ok := framews.TokenFromSubprotocol(r.Header)
	if !ok {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	a, e := h.o.Authenticator.Authenticate(r.Context(), token)
	if e != nil {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if a.IsScoped() || a.MCPOnly {
		problem(w, r, forbidden("share-scoped and MCP-only tokens cannot open the live browser"))
		return
	}
	if e = h.rootLiveGate(r.Context(), a); e != nil {
		problem(w, r, e)
		return
	}
	rt := h.o.Runtime.IfStarted()
	if rt == nil {
		liveNotFound(w, r)
		return
	}
	session := rt.Session(tabID)
	if session == nil || !session.IsLive() {
		liveNotFound(w, r)
		return
	}
	grant, user := h.grantFor(r.Context(), token, session)
	if user == nil {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if grant == ViewerDenied {
		liveNotFound(w, r)
		return
	}
	socket, e := framews.UpgradeProtocol(w, r, func(c net.Conn) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.closing || l.ctx.Err() != nil {
			return false
		}
		l.conn = c
		return true
	}, browserlive.MaxClientFrameBytes, framews.BearerSubprotocol)
	if e != nil {
		return
	}
	defer socket.Close()
	socket.SetReadLimit(browserlive.MaxClientFrameBytes)
	h.serveViewer(r.Context(), socket, token, *user, session, grant)
}

type liveSocket interface {
	ReadMessage() (int, []byte, error)
	WriteMessage(int, []byte) error
	WriteControl(int, []byte, time.Time) error
	Close() error
}
type liveIncoming struct {
	kind int
	body []byte
	err  error
}
type liveOutgoing struct {
	message browserlive.ViewerOut
	ok      bool
}

// The socket loop never awaits CDP input or a grant database lookup. Both use
// independent, bounded tasks, while ack messages go straight to the viewer.
func (h *LiveHandler) serveViewer(parent context.Context, socket liveSocket, token string, user identity.User, session LiveSession, grant ViewerGrant) {
	handle, e := session.Attach(user.ID, grant == ViewerDrive)
	if e != nil {
		_ = socket.WriteMessage(ws.TextMessage, []byte(browserlive.ErrorMsg("engine_unavailable", e.Error()).ToJSON()))
		_ = socket.WriteControl(ws.CloseMessage, nil, time.Now().Add(time.Second))
		return
	}
	ctx, cancel := context.WithCancel(parent)
	var tasks sync.WaitGroup
	defer func() { cancel(); _ = socket.Close(); tasks.Wait(); handle.Close() }()
	incoming := make(chan liveIncoming, 1)
	outgoing := make(chan liveOutgoing, 1)
	input := make(chan browserlive.ClientMsg, 256)
	recheck := make(chan ViewerGrant, 4)
	tasks.Add(4)
	go func() {
		defer tasks.Done()
		for {
			kind, b, e := socket.ReadMessage()
			select {
			case incoming <- liveIncoming{kind, b, e}:
			case <-ctx.Done():
				return
			}
			if e != nil {
				return
			}
		}
	}()
	go func() {
		defer tasks.Done()
		for {
			m, ok := handle.Recv(ctx)
			select {
			case outgoing <- liveOutgoing{m, ok}:
			case <-ctx.Done():
				return
			}
			if !ok {
				return
			}
		}
	}()
	go func() {
		defer tasks.Done()
		for {
			select {
			case m := <-input:
				handle.Handle(ctx, m)
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		defer tasks.Done()
		defer close(recheck)
		ticks, stop := h.o.Ticks(5 * time.Second)
		defer stop()
		for {
			select {
			case <-ticks:
				g, _ := h.grantFor(ctx, token, session)
				select {
				case recheck <- g:
				case <-ctx.Done():
					return
				}
				if g == ViewerDenied {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	pings, stopPings := h.o.Ticks(30 * time.Second)
	defer stopPings()
	current := grant
loop:
	for {
		select {
		case out := <-outgoing:
			if !out.ok {
				break loop
			}
			kind, b := ws.TextMessage, []byte(out.message.Text)
			if out.message.Frame != nil {
				kind, b = ws.BinaryMessage, out.message.Frame
			}
			if socket.WriteMessage(kind, b) != nil {
				break loop
			}
		case in := <-incoming:
			if in.err != nil || in.kind == ws.CloseMessage {
				break loop
			}
			if in.kind != ws.TextMessage {
				continue
			}
			m, e := browserlive.ParseClientMsg(string(in.body))
			if e != nil {
				_ = socket.WriteMessage(ws.TextMessage, []byte(browserlive.ErrorMsg("bad_frame", e.Error()).ToJSON()))
				continue
			}
			if m.Type == "ack" {
				handle.Handle(ctx, m)
			} else {
				select {
				case input <- m:
				default:
				}
			}
		case g, ok := <-recheck:
			if !ok || g == ViewerDenied {
				_ = socket.WriteMessage(ws.TextMessage, []byte((browserlive.ServerMsg{Type: "closed", Reason: "revoked"}).ToJSON()))
				break loop
			}
			if g == ViewerWatch && current == ViewerDrive {
				current = g
				handle.SetCanDrive(false)
			}
		case <-pings:
			if socket.WriteMessage(ws.PingMessage, nil) != nil {
				break loop
			}
		case <-ctx.Done():
			break loop
		}
	}
	// A bounded control write lets server shutdown close a wedged peer and join
	// the read/input/recheck tasks without retaining its viewer indefinitely.
	cancel()
	_ = socket.WriteControl(ws.CloseMessage, nil, time.Now().Add(time.Second))
}
