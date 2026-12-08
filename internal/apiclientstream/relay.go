package apiclientstream

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	ws "github.com/gorilla/websocket"
	"io"
	"net/http"
	"net/url"
	"otto/internal/apiclient"
	"sync"
	"time"
	"unicode/utf8"
)

type incoming struct {
	kind int
	raw  []byte
	err  error
}

func (h *Handler) serve(ctx context.Context, c *ws.Conn, wid string, actor apiclient.Actor) {
	ctx, cancel := context.WithCancel(ctx)
	in := make(chan incoming, 1)
	readerDone := make(chan struct{})
	// Tungstenite exposes control frames to recv; Gorilla normally consumes
	// them internally. Forward them so any frame cancels a connecting request.
	control := func(kind int, data string) error {
		select {
		case in <- incoming{kind: kind, raw: []byte(data)}:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ping := c.PingHandler()
	c.SetPingHandler(func(data string) error {
		if err := ping(data); err != nil {
			return err
		}
		return control(ws.PingMessage, data)
	})
	c.SetPongHandler(func(data string) error { return control(ws.PongMessage, data) })
	go func() {
		defer close(readerDone)
		for {
			k, b, err := readMessage(c)
			select {
			case in <- incoming{k, b, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() { cancel(); c.Close(); <-readerDone }()
	var first incoming
	for {
		select {
		case <-ctx.Done():
			return
		case first = <-in:
			if first.err != nil {
				return
			}
			if first.kind == ws.TextMessage {
				goto opened
			}
		}
	}
opened:
	spec, err := decodeOpen(first.raw)
	if err != nil {
		writeFrame(c, map[string]any{"type": "error", "message": "bad open spec: " + err.Error()})
		return
	}
	if spec.Action != "open" {
		writeFrame(c, map[string]any{"type": "error", "message": "first frame must be an 'open'"})
		return
	}
	switch spec.Kind {
	case "sse":
		h.sse(ctx, c, in, wid, actor, spec)
	case "websocket", "ws":
		h.websocket(ctx, c, in, wid, actor, spec)
	default:
		writeFrame(c, map[string]any{"type": "error", "message": "unknown kind: " + spec.Kind})
	}
}

type sseConnection struct {
	p        *apiclient.PreparedStream
	response *http.Response
	err      error
}

func (h *Handler) sse(parent context.Context, c *ws.Conn, in <-chan incoming, wid string, actor apiclient.Actor, s openSpec) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	connected := make(chan sseConnection, 1)
	go func() {
		p, err := h.o.Executor.PrepareStream(ctx, wid, actor, s.Request)
		var response *http.Response
		if err == nil {
			response, err = p.OpenSSE()
		}
		connected <- sseConnection{p, response, err}
	}()
	var x sseConnection
	select {
	case x = <-connected:
	case <-in:
		cancel()
		x = <-connected
		if x.response != nil {
			x.response.Body.Close()
		}
		if x.p != nil {
			x.p.Close()
		}
		return
	case <-ctx.Done():
		x = <-connected
		if x.response != nil {
			x.response.Body.Close()
		}
		if x.p != nil {
			x.p.Close()
		}
		return
	}
	if x.p != nil {
		defer x.p.Close()
	}
	if x.err != nil {
		writeFrame(c, map[string]any{"type": "error", "message": scrubStreamError(x.p, x.err)})
		return
	}
	defer x.response.Body.Close()
	if err := writeFrame(c, map[string]any{"type": "open", "detail": fmt.Sprintf("%d %s — streaming events", x.response.StatusCode, sourceStatusReason(x.response.StatusCode))}); err != nil {
		return
	}
	chunks := make(chan struct {
		raw []byte
		err error
	}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			b := make([]byte, 32<<10)
			n, err := x.response.Body.Read(b)
			select {
			case chunks <- struct {
				raw []byte
				err error
			}{b[:n], err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() { cancel(); x.response.Body.Close(); <-done }()
	f := sseFramer{}
loop:
	for {
		select {
		case <-x.p.Context().Done():
			return
		case <-ctx.Done():
			return
		case msg := <-in:
			if msg.err != nil {
				return
			}
			a, _ := action(msg.raw)
			if msg.kind == ws.TextMessage && a == "close" {
				break loop
			}
		case chunk := <-chunks:
			if len(chunk.raw) > 0 {
				if f.pending()+len(chunk.raw) > 1<<20 {
					writeFrame(c, map[string]any{"type": "error", "message": "SSE event exceeds 1 MiB"})
					return
				}
				for _, block := range f.push(chunk.raw) {
					if e := parseSSEEvent(block); e != nil {
						if actor.Agent {
							e.Event = x.p.Scrub(e.Event)
							e.Data = x.p.Scrub(e.Data)
							e.ID = x.p.Scrub(e.ID)
						}
						if writeFrame(c, e) != nil {
							return
						}
					}
				}
			}
			if chunk.err != nil {
				if chunk.err != io.EOF {
					writeFrame(c, map[string]any{"type": "error", "message": scrubStreamError(x.p, chunk.err)})
				}
				break loop
			}
		}
	}
	writeFrame(c, map[string]any{"type": "closed", "detail": "stream ended"})
	c.WriteMessage(ws.CloseMessage, []byte{})
}

type wsConnection struct {
	p      *apiclient.PreparedStream
	socket *ws.Conn
	err    error
}

func (h *Handler) websocket(parent context.Context, c *ws.Conn, in <-chan incoming, wid string, actor apiclient.Actor, s openSpec) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	fired := make(chan struct{})
	timer := time.AfterFunc(apiclient.StreamConnectTimeout(s.Request), func() { cancel(); close(fired) })
	var timerOnce sync.Once
	timedOut := false
	finishTimer := func() bool {
		timerOnce.Do(func() {
			timedOut = !timer.Stop()
			if timedOut {
				<-fired
			}
		})
		return timedOut
	}
	defer finishTimer()
	connected := make(chan wsConnection, 1)
	go func() {
		p, err := h.o.Executor.PrepareWebSocket(ctx, wid, actor, s.Request)
		var socket *ws.Conn
		if err == nil {
			socket, err = p.OpenWebSocket()
		}
		connected <- wsConnection{p, socket, err}
	}()
	var x wsConnection
	select {
	case x = <-connected:
	case <-in:
		cancel()
		x = <-connected
		if x.p != nil {
			x.p.Close()
		}
		return
	case <-ctx.Done():
		x = <-connected
		if x.p != nil {
			x.p.Close()
		}
		if parent.Err() == nil {
			writeFrame(c, map[string]any{"type": "error", "message": "WebSocket connection timed out"})
		}
		return
	}
	if finishTimer() {
		if x.p != nil {
			x.p.Close()
		}
		if parent.Err() == nil {
			writeFrame(c, map[string]any{"type": "error", "message": "WebSocket connection timed out"})
		}
		return
	}
	if x.p != nil {
		defer x.p.Close()
	}
	if x.err != nil {
		writeFrame(c, map[string]any{"type": "error", "message": scrubStreamError(x.p, x.err)})
		return
	}
	defer x.socket.Close()
	if writeFrame(c, map[string]any{"type": "open", "detail": "connected"}) != nil {
		return
	}
	up := make(chan incoming, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			k, b, err := readMessage(x.socket)
			select {
			case up <- incoming{k, b, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() { cancel(); x.socket.Close(); <-done }()
loop:
	for {
		select {
		case <-ctx.Done():
			return
		case <-x.p.Context().Done():
			return
		case msg := <-in:
			if msg.err != nil {
				break loop
			}
			if msg.kind != ws.TextMessage {
				continue
			}
			a, data := action(msg.raw)
			switch a {
			case "close":
				break loop
			case "send":
				if x.socket.WriteMessage(ws.TextMessage, []byte(data)) != nil {
					writeFrame(c, map[string]any{"type": "error", "message": "upstream send failed"})
					break loop
				}
				writeFrame(c, map[string]any{"type": "message", "dir": "out", "data": data, "binary": false})
			}
		case msg := <-up:
			if msg.err != nil {
				if orderly, message := sourceUpstreamError(msg.err); !orderly {
					writeFrame(c, map[string]any{"type": "error", "message": x.p.Scrub(message)})
				}
				break loop
			}
			if msg.kind == ws.TextMessage || msg.kind == ws.BinaryMessage {
				binary := msg.kind == ws.BinaryMessage
				var data string
				if binary {
					raw := msg.raw
					if actor.Agent {
						raw = []byte(x.p.Scrub(string(raw)))
					}
					data = base64.StdEncoding.EncodeToString(raw)
				} else {
					data = string(msg.raw)
					if actor.Agent {
						data = x.p.Scrub(data)
					}
				}
				if writeFrame(c, map[string]any{"type": "message", "dir": "in", "data": data, "binary": binary}) != nil {
					return
				}
			}
		}
	}
	x.socket.WriteMessage(ws.CloseMessage, []byte{})
	writeFrame(c, map[string]any{"type": "closed", "detail": "disconnected"})
	c.WriteMessage(ws.CloseMessage, []byte{})
}

func scrubStreamError(p *apiclient.PreparedStream, err error) string {
	if err == nil {
		return ""
	}
	var u *url.Error
	if errors.As(err, &u) && u.Err != nil {
		err = u.Err
	}
	return p.Scrub(err.Error())
}

func readMessage(c *ws.Conn) (int, []byte, error) {
	k, b, err := c.ReadMessage()
	if err == nil && k == ws.TextMessage && !utf8.Valid(b) {
		return k, nil, sourceUTF8Error(b)
	}
	return k, b, err
}

func sourceStatusReason(code int) string {
	reason := http.StatusText(code)
	if reason == "" {
		return "<unknown status code>"
	}
	return reason
}

// Gorilla reports received Close frames as a public typed CloseError. Every
// valid received code (including1008) is orderly in source;1006 is its synthetic
// missing-close EOF sentinel, never a valid received wire close code.
func sourceUpstreamError(err error) (bool, string) {
	var closed *ws.CloseError
	if errors.As(err, &closed) {
		if closed.Code == ws.CloseAbnormalClosure {
			return false, "WebSocket protocol error: Connection reset without closing handshake"
		}
		return true, ""
	}
	return false, err.Error()
}
func sourceUTF8Error(raw []byte) error {
	for i := 0; i < len(raw); {
		_, n := utf8.DecodeRune(raw[i:])
		if n != 1 || raw[i] < 128 {
			i += n
			continue
		}
		lead := raw[i]
		width := 1
		switch {
		case lead >= 0xc2 && lead <= 0xdf:
			width = 2
		case lead >= 0xe0 && lead <= 0xef:
			width = 3
		case lead >= 0xf0 && lead <= 0xf4:
			width = 4
		}
		if width == 1 {
			return fmt.Errorf("UTF-8 encoding error: invalid utf-8 sequence of 1 bytes from index %d", i)
		}
		for j := 1; j < width; j++ {
			if i+j >= len(raw) {
				return fmt.Errorf("UTF-8 encoding error: incomplete utf-8 byte sequence from index %d", i)
			}
			b := raw[i+j]
			valid := b >= 0x80 && b <= 0xbf
			if j == 1 {
				switch lead {
				case 0xe0:
					valid = b >= 0xa0 && b <= 0xbf
				case 0xed:
					valid = b >= 0x80 && b <= 0x9f
				case 0xf0:
					valid = b >= 0x90 && b <= 0xbf
				case 0xf4:
					valid = b >= 0x80 && b <= 0x8f
				}
			}
			if !valid {
				return fmt.Errorf("UTF-8 encoding error: invalid utf-8 sequence of %d bytes from index %d", j, i)
			}
		}
		i += width
	}
	return errors.New("UTF-8 encoding error")
}
