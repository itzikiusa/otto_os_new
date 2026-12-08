package sessionhttp

import (
	"context"
	"errors"
	ws "github.com/gorilla/websocket"
	"net"
	"net/http"
	"net/url"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/rooms/capability"
	"otto/internal/rooms/session"
	"otto/internal/telemetryrequest"
	sourcews "otto/internal/websocket"
	"time"
	"unicode/utf8"
)

const socketLimit = 65536
const socketSendTimeout = 2 * time.Second

func (s *Server) membershipRoute(w http.ResponseWriter, r *http.Request) bool {
	p, ok := match(r.URL.EscapedPath(), "/ws/rooms/{id}")
	if !ok {
		return false
	}
	telemetryrequest.SelectedRoute(r, "/ws/rooms/{id}")
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(405)
		return true
	}
	id, e := url.PathUnescape(p["id"])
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
	conn, release, e := s.upgrade(w, r)
	if e != nil {
		return true
	}
	defer release()
	s.runMembership(conn, id, member)
	return true
}
func (s *Server) upgrade(w http.ResponseWriter, r *http.Request) (*ws.Conn, func(), error) {
	var owned net.Conn
	conn, e := sourcews.UpgradeProtocol(w, r, func(c net.Conn) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			return false
		}
		s.connections[c] = struct{}{}
		owned = c
		return true
	}, socketLimit, "otto-room")
	release := func() {
		if conn != nil {
			_ = conn.Close()
		}
		if owned != nil {
			s.mu.Lock()
			delete(s.connections, owned)
			s.mu.Unlock()
			_ = owned.Close()
		}
	}
	if e != nil {
		release()
	}
	return conn, release, e
}
func sendFrame(conn *ws.Conn, kind int, raw []byte) error {
	if e := conn.SetWriteDeadline(time.Now().Add(socketSendTimeout)); e != nil {
		return e
	}
	return conn.WriteMessage(kind, raw)
}
func sendEvent(conn *ws.Conn, event session.Event) error {
	b, e := event.MarshalJSON()
	if e != nil {
		return e
	}
	return sendFrame(conn, ws.TextMessage, b)
}
func errorEvent(e error) session.Event {
	_, p := core.AsProblem(e)
	return session.Event{Type: "error", Code: p.Code, Message: e.Error()}
}

type wireFrame struct {
	kind int
	raw  []byte
	err  error
}

func readFrames(ctx context.Context, conn *ws.Conn) (<-chan wireFrame, <-chan struct{}) {
	incoming := make(chan wireFrame, 1)
	done := make(chan struct{})
	publish := func(frame wireFrame) error {
		select {
		case incoming <- frame:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	conn.SetReadLimit(socketLimit)
	conn.SetPingHandler(func(data string) error { return publish(wireFrame{kind: ws.PingMessage, raw: []byte(data)}) })
	conn.SetPongHandler(func(data string) error { return publish(wireFrame{kind: ws.PongMessage, raw: []byte(data)}) })
	go func() {
		defer close(done)
		for {
			kind, raw, e := conn.ReadMessage()
			if publish(wireFrame{kind, raw, e}) != nil || e != nil {
				return
			}
		}
	}()
	return incoming, done
}
func (s *Server) runMembership(conn *ws.Conn, id, member string) {
	connected, e := s.o.Service.Connect(s.ctx, id, member)
	if e != nil {
		return
	}
	defer s.o.Service.Disconnect(context.WithoutCancel(s.ctx), id, member, connected.Generation)
	defer connected.Notices.Close()
	if sendEvent(conn, session.Event{Type: "snapshot", Room: &connected.Initial}) != nil {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	incoming, readerDone := readFrames(ctx, conn)
	defer func() { cancel(); _ = conn.Close(); <-readerDone }()
	wireRate := capability.NewBucket(time.Now(), 120)
	nextTick := time.Now()
	tick := time.NewTimer(0)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-incoming:
			if wireRate.TakeAt(time.Now(), 64, 120, session.RateLimited) != nil {
				return
			}
			if frame.err != nil {
				return
			}
			var action session.Action
			switch frame.kind {
			case ws.PongMessage:
				action = session.Action{Type: "heartbeat"}
			case ws.PingMessage:
				if sendFrame(conn, ws.PongMessage, frame.raw) != nil {
					return
				}
				continue
			case ws.TextMessage:
				if !utf8.Valid(frame.raw) {
					return
				}
				action, e = session.DecodeAction(frame.raw)
				if e != nil {
					if sendEvent(conn, session.Event{Type: "error", Code: "invalid", Message: "Unknown or malformed room action"}) != nil {
						return
					}
					continue
				}
				if action.Type == "annotation" && len(frame.raw) > 8192 {
					if sendEvent(conn, session.Event{Type: "error", Code: "invalid", Message: "Annotation exceeds 8 KiB"}) != nil {
						return
					}
					continue
				}
			default:
				return
			}
			response, e := s.o.Service.Apply(ctx, id, member, connected.Generation, action)
			if e != nil {
				if !s.o.Service.SocketCurrent(ctx, id, member, connected.Generation) {
					return
				}
				if sendEvent(conn, errorEvent(e)) != nil {
					return
				}
			} else if response != nil {
				if sendEvent(conn, *response) != nil {
					return
				}
			}
		case <-connected.Notices.Ready():
			notice, noticeError := connected.Notices.TryRecv()
			if errors.Is(noticeError, session.ErrEmpty) {
				continue
			}
			var value *session.Notice
			if noticeError == nil {
				value = &notice
			}
			event, keep := s.o.Service.ProjectNotice(ctx, id, member, connected.Generation, value)
			if event != nil && sendEvent(conn, *event) != nil {
				return
			}
			if !keep {
				return
			}
		case <-tick.C:
			if !s.o.Service.SocketAlive(ctx, id, member, connected.Generation) {
				return
			}
			if sendEvent(conn, session.Event{Type: "heartbeat"}) != nil || sendFrame(conn, ws.PingMessage, nil) != nil {
				return
			}
			nextTick = nextTick.Add(5 * time.Second)
			tick.Reset(max(time.Until(nextTick), 0))
		}
	}
}
