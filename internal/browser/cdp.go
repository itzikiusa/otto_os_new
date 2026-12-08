package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
	"net/http"
	"otto/internal/orderedjson"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type CDPErrorKind uint8

const (
	CDPConnect CDPErrorKind = iota
	CDPClosed
	CDPProtocol
	CDPTimeout
	CDPBlocked
)

type CDPError struct {
	Kind    CDPErrorKind
	Message string
	Cause   error
}

func (e *CDPError) Error() string {
	switch e.Kind {
	case CDPConnect:
		return "websocket connect failed: " + e.Message
	case CDPClosed:
		return "websocket closed"
	case CDPProtocol:
		return "cdp protocol error: " + e.Message
	case CDPTimeout:
		return "timed out waiting for " + e.Message
	default:
		return "navigation to " + e.Message + " blocked (SSRF guard)"
	}
}
func (e *CDPError) Unwrap() error { return e.Cause }

type cdpEvent struct {
	method string
	params any
}
type CDPClient struct {
	conn          *websocket.Conn
	next          atomic.Uint64
	mu            sync.Mutex
	pending       map[uint64]chan any
	events        []cdpEvent
	eventsClosed  bool
	eventSignal   chan struct{}
	queue         [][]byte
	writerStopped bool
	outSignal     chan struct{}
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	once          sync.Once
	callBudget    time.Duration
}

// DialCDP connects the trusted configured sidecar transport, not a target page.
// It is deliberately direct: source connect_async does not consult HTTP proxies.
func DialCDP(ctx context.Context, endpoint string) (*CDPClient, error) {
	dialCtx, cancel := context.WithTimeout(ctx, PageTimeoutSeconds*time.Second)
	defer cancel()
	conn, resp, err := (&websocket.Dialer{Proxy: nil, NetDialContext: dialCDPTransport, NetDialTLSContext: dialCDPTLSTransport, HandshakeTimeout: PageTimeoutSeconds * time.Second}).DialContext(dialCtx, endpoint, http.Header{})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		if dialCtx.Err() != nil {
			return nil, &CDPError{Kind: CDPTimeout, Message: "websocket handshake", Cause: err}
		}
		return nil, &CDPError{Kind: CDPConnect, Message: err.Error(), Cause: err}
	}
	// tungstenite's default max_message_size is64MiB, independently of the
	// transport's16MiB per-frame bound; the page snapshot itself
	// is separately checked against the source2MiB cap after evaluation.
	conn.SetReadLimit(64 << 20)
	owned, stop := context.WithCancel(context.Background())
	c := &CDPClient{conn: conn, pending: map[uint64]chan any{}, eventSignal: make(chan struct{}, 1), outSignal: make(chan struct{}, 1), ctx: owned, cancel: stop, callBudget: PageTimeoutSeconds * time.Second}
	c.wg.Add(2)
	go c.read()
	go c.write()
	return c, nil
}
func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
func (c *CDPClient) read() {
	defer c.wg.Done()
	defer func() { c.mu.Lock(); c.eventsClosed = true; c.mu.Unlock(); signal(c.eventSignal) }()
	for {
		kind, raw, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		if kind != websocket.TextMessage {
			continue
		}
		// tungstenite rejects invalid UTF-8 as a transport error; it is not
		// the source's separately ignored malformed-JSON case.
		if !utf8.Valid(raw) {
			return
		}
		v, err := orderedjson.Decode(raw)
		if err != nil {
			continue
		}
		if id, ok := cdpU64(cdpField(v, "id")); ok {
			c.mu.Lock()
			reply := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if reply != nil {
				reply <- v
			}
		} else if method, ok := cdpField(v, "method").(string); ok {
			c.mu.Lock()
			c.events = append(c.events, cdpEvent{method, cdpField(v, "params")})
			c.mu.Unlock()
			signal(c.eventSignal)
		}
	}
}
func (c *CDPClient) write() {
	defer c.wg.Done()
	defer func() { c.mu.Lock(); c.writerStopped = true; c.queue = nil; c.mu.Unlock() }()
	for {
		c.mu.Lock()
		if len(c.queue) > 0 {
			raw := c.queue[0]
			c.queue[0] = nil
			c.queue = c.queue[1:]
			c.mu.Unlock()
			if c.conn.WriteMessage(websocket.TextMessage, raw) != nil {
				return
			}
			continue
		}
		c.mu.Unlock()
		select {
		case <-c.ctx.Done():
			return
		case <-c.outSignal:
		}
	}
}
func (c *CDPClient) call(parent context.Context, method string, params any, session string) (any, error) {
	if err := parent.Err(); err != nil {
		return nil, context.Cause(parent)
	}
	id := c.next.Add(1)
	frame := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		frame["sessionId"] = session
	}
	raw, err := orderedjson.Marshal(frame)
	if err != nil {
		return nil, &CDPError{Kind: CDPProtocol, Message: err.Error()}
	}
	reply := make(chan any, 1)
	c.mu.Lock()
	if c.writerStopped || c.ctx.Err() != nil {
		c.mu.Unlock()
		return nil, &CDPError{Kind: CDPClosed}
	}
	c.pending[id] = reply
	c.queue = append(c.queue, raw)
	c.mu.Unlock()
	signal(c.outSignal)
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(parent, c.callBudget)
	defer cancel()
	var v any
	select {
	case v = <-reply:
	case <-c.ctx.Done():
		return nil, &CDPError{Kind: CDPClosed}
	case <-ctx.Done():
		if parent.Err() != nil {
			return nil, context.Cause(parent)
		}
		return nil, &CDPError{Kind: CDPTimeout, Message: method}
	}
	if errorValue, ok := cdpLookup(v, "error"); ok {
		encoded, _ := orderedjson.Marshal(errorValue)
		return nil, &CDPError{Kind: CDPProtocol, Message: string(encoded)}
	}
	return cdpField(v, "result"), nil
}
func (c *CDPClient) nextEvent(ctx context.Context) (cdpEvent, error) {
	for {
		c.mu.Lock()
		if len(c.events) > 0 {
			event := c.events[0]
			c.events[0] = cdpEvent{}
			c.events = c.events[1:]
			c.mu.Unlock()
			return event, nil
		}
		closed := c.eventsClosed
		c.mu.Unlock()
		if closed {
			return cdpEvent{}, &CDPError{Kind: CDPClosed}
		}
		select {
		case <-ctx.Done():
			return cdpEvent{}, context.Cause(ctx)
		case <-c.ctx.Done():
			return cdpEvent{}, &CDPError{Kind: CDPClosed}
		case <-c.eventSignal:
		}
	}
}
func (c *CDPClient) Close() error {
	c.once.Do(func() {
		c.cancel()
		c.conn.Close()
		c.wg.Wait()
		c.mu.Lock()
		c.queue = nil
		c.events = nil
		c.mu.Unlock()
	})
	return nil
}
func cdpLookup(v any, key string) (any, bool) {
	switch object := v.(type) {
	case *orderedjson.Object:
		return object.Get(key)
	case map[string]any:
		x, ok := object[key]
		return x, ok
	}
	return nil, false
}
func cdpField(v any, key string) any { x, _ := cdpLookup(v, key); return x }
func cdpString(v any) string         { s, _ := v.(string); return s }
func cdpU64(v any) (uint64, bool) {
	switch value := v.(type) {
	case json.Number:
		n, e := strconv.ParseUint(string(value), 10, 64)
		return n, e == nil
	case uint64:
		return value, true
	}
	return 0, false
}
func (c *CDPClient) stringCall(ctx context.Context, method string, params any, session, key string) (string, error) {
	v, e := c.call(ctx, method, params, session)
	if e != nil {
		return "", e
	}
	s, ok := cdpField(v, key).(string)
	if !ok {
		return "", &CDPError{Kind: CDPProtocol, Message: method + ": no " + key}
	}
	return s, nil
}
func (c *CDPClient) evaluate(ctx context.Context, session, expression string) (any, error) {
	v, e := c.call(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}, session)
	if e != nil {
		return nil, e
	}
	if details, ok := cdpLookup(v, "exceptionDetails"); ok {
		raw, _ := orderedjson.Marshal(details)
		return nil, &CDPError{Kind: CDPProtocol, Message: fmt.Sprintf("Runtime.evaluate threw: %s", raw)}
	}
	return cdpField(cdpField(v, "result"), "value"), nil
}
