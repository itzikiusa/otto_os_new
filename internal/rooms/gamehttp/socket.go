package gamehttp

import (
	"context"
	"errors"
	ws "github.com/gorilla/websocket"
	"net"
	"net/http"
	"otto/internal/core"
	"otto/internal/rooms/capability"
	"otto/internal/rooms/games"
	sourcews "otto/internal/websocket"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const maxMessage = 20480

func (s *Server) upgrade(w http.ResponseWriter, r *http.Request, id string) {
	// Path extraction precedes Axum's WebSocketUpgrade extractor; all handler
	// capability checks follow it. Owner Authorization never participates.
	if !sourcews.CheckUpgrade(w, r) {
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	token, e := capability.SocketToken(r.Header, "otto-game")
	if e != nil {
		problem(w, r, e)
		return
	}
	index, e := s.o.Registry.Authenticate(id, token)
	if e != nil {
		problem(w, r, e)
		return
	}
	room, e := s.o.Registry.Get(id)
	if e != nil {
		problem(w, r, e)
		return
	}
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
	}, maxMessage, "otto-game")
	defer func() {
		if owned != nil {
			s.mu.Lock()
			delete(s.connections, owned)
			s.mu.Unlock()
			_ = owned.Close()
		}
	}()
	if e != nil {
		return
	}
	defer conn.Close()
	s.run(room, index, conn)
}
func (s *Server) send(conn *ws.Conn, e games.Event) error {
	raw, err := e.MarshalJSON()
	if err != nil {
		return err
	}
	if err = conn.SetWriteDeadline(time.Now().Add(s.timings.send)); err != nil {
		return err
	}
	return conn.WriteMessage(ws.TextMessage, raw)
}

type frame struct {
	kind int
	raw  []byte
	err  error
}

func (s *Server) run(room *games.Room, index int, conn *ws.Conn) {
	sub, id, e := room.SubscribeAndConnect(index)
	if e != nil {
		_ = s.send(conn, games.Event{Type: games.ErrorEvent, Message: e.Error()})
		return
	}
	defer sub.Close()
	defer room.Disconnect(index, id)
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	conn.SetReadLimit(maxMessage)
	var heartbeatMu sync.Mutex
	heartbeat := time.Now()
	refresh := func() { heartbeatMu.Lock(); heartbeat = time.Now(); heartbeatMu.Unlock() }
	conn.SetPongHandler(func(string) error { refresh(); return nil })
	incoming := make(chan frame, 1)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			kind, raw, err := conn.ReadMessage()
			if err == nil && kind == ws.TextMessage && utf8.Valid(raw) {
				refresh()
			}
			select {
			case incoming <- frame{kind, raw, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() { cancel(); _ = conn.Close(); sub.Close(); <-readerDone }()
	tick := time.NewTicker(s.timings.heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Ready():
			notice, noticeError := sub.TryRecv()
			if errors.Is(noticeError, games.ErrEmpty) {
				continue
			}
			if noticeError != nil {
				_ = s.send(conn, games.Event{Type: games.ErrorEvent, Message: "Connection fell behind; reconnect to the game"})
				return
			}
			if notice.To.Includes(index) {
				if s.send(conn, notice.Event) != nil || notice.Event.Type == games.ClosedEvent {
					return
				}
			}
		case f := <-incoming:
			if f.err != nil || f.kind != ws.TextMessage || !utf8.Valid(f.raw) {
				return
			}
			command, parseError := parseCommand(f.raw)
			var err error
			if parseError != nil {
				err = core.Error{Kind: core.Invalid, Detail: "Invalid game command"}
			} else {
				err = room.Apply(index, id, command)
			}
			if err != nil {
				var typed core.Error
				fatal := errors.As(err, &typed) && typed.Kind == core.Unauthorized || strings.Contains(err.Error(), games.RateLimited)
				if s.send(conn, games.Event{Type: games.ErrorEvent, Message: err.Error()}) != nil || fatal || parseError != nil {
					return
				}
			}
		case <-tick.C:
			heartbeatMu.Lock()
			expired := time.Since(heartbeat) > s.timings.inbound
			heartbeatMu.Unlock()
			if expired {
				return
			}
		}
	}
}
