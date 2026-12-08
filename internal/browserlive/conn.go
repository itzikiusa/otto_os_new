package browserlive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"otto/internal/browser"
	"otto/internal/orderedjson"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const CDPMaxMessageBytes = 96 * 1024 * 1024
const CDPQueueMessages = 256
const CDPQueueBytes = 32 * 1024 * 1024
const CDPCallTimeout = 30 * time.Second

type byteBudget struct {
	mu   sync.Mutex
	used int
}

func (b *byteBudget) take(n int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n < 0 || n > CDPQueueBytes-b.used {
		return false
	}
	b.used += n
	return true
}
func (b *byteBudget) put(n int) { b.mu.Lock(); b.used -= n; b.mu.Unlock() }

type eventLease struct {
	once   sync.Once
	budget *byteBudget
	charge int
}
type CDPEvent struct {
	Method         string
	Params         json.RawMessage
	SessionID      string
	SessionPresent bool
	lease          *eventLease
}

// Release ends the decoded-event charge. Each consumer releases after it has
// processed the event, matching the source OwnedSemaphorePermit lifetime.
func (e *CDPEvent) Release() {
	if e != nil && e.lease != nil {
		e.lease.once.Do(func() { e.lease.budget.put(e.lease.charge) })
	}
}

type EventStream struct {
	mu     sync.Mutex
	queue  chan *CDPEvent
	closed bool
}

func NewEventStream() *EventStream {
	return &EventStream{queue: make(chan *CDPEvent, CDPQueueMessages)}
}
func (s *EventStream) offer(e *CDPEvent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		e.Release()
		return true
	}
	select {
	case s.queue <- e:
		return true
	default:
		e.Release()
		return false
	}
}
func (s *EventStream) Next(ctx context.Context) (*CDPEvent, error) {
	select {
	case e, ok := <-s.queue:
		if !ok {
			return nil, closedCDP()
		}
		return e, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *EventStream) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.queue)
	for e := range s.queue {
		e.Release()
	}
}

type pipeResult struct {
	value json.RawMessage
	err   error
}
type pipeFrame struct {
	data   []byte
	charge int
}
type CDPConn struct {
	mu                     sync.Mutex
	closed                 bool
	pending                map[uint64]chan pipeResult
	routes                 map[string]*EventStream
	next                   atomic.Uint64
	out                    chan pipeFrame
	outBudget, eventBudget byteBudget
	browser                *EventStream
	read                   io.ReadCloser
	write                  io.WriteCloser
	done                   chan struct{}
	joined                 chan struct{}
	wg                     sync.WaitGroup
}

func closedCDP() error { return &browser.CDPError{Kind: browser.CDPClosed} }
func StartCDP(read io.ReadCloser, write io.WriteCloser) (*CDPConn, *EventStream) {
	c := &CDPConn{pending: map[uint64]chan pipeResult{}, routes: map[string]*EventStream{}, out: make(chan pipeFrame, CDPQueueMessages), browser: NewEventStream(), read: read, write: write, done: make(chan struct{}), joined: make(chan struct{})}
	c.wg.Add(2)
	go c.readLoop()
	go c.writeLoop()
	go func() { c.wg.Wait(); close(c.joined) }()
	return c, c.browser
}
func (c *CDPConn) IsClosed() bool    { c.mu.Lock(); defer c.mu.Unlock(); return c.closed }
func (c *CDPConn) PendingCount() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.pending) }
func (c *CDPConn) Route(id string, s *EventStream) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.routes[id] = s
	}
}
func (c *CDPConn) Unroute(id string)       { c.mu.Lock(); delete(c.routes, id); c.mu.Unlock() }
func (c *CDPConn) Closed() <-chan struct{} { return c.done }
func (c *CDPConn) shutdown() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	close(c.done)
	for id, ch := range c.pending {
		delete(c.pending, id)
		ch <- pipeResult{err: closedCDP()}
	}
	routes := c.routes
	c.routes = map[string]*EventStream{}
	c.mu.Unlock()
	c.read.Close()
	c.write.Close()
	for _, s := range routes {
		s.Close()
	}
	c.browser.Close()
}
func (c *CDPConn) Shutdown() { c.shutdown() }
func (c *CDPConn) Close(ctx context.Context) error {
	c.shutdown()
	select {
	case <-c.joined:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *CDPConn) enqueue(b []byte) bool {
	charge := len(b) + 64
	if !c.outBudget.take(charge) {
		c.shutdown()
		return false
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.outBudget.put(charge)
		return false
	}
	select {
	case c.out <- pipeFrame{b, charge}:
		c.mu.Unlock()
		return true
	default:
		c.mu.Unlock()
		c.outBudget.put(charge)
		c.shutdown()
		return false
	}
}
func (c *CDPConn) Call(ctx context.Context, method string, params any, session string) (json.RawMessage, error) {
	return c.CallWithTimeout(ctx, method, params, session, CDPCallTimeout)
}
func (c *CDPConn) CallWithTimeout(ctx context.Context, method string, params any, session string, timeout time.Duration) (json.RawMessage, error) {
	var sid *string
	if session != "" {
		sid = &session
	}
	return c.CallOptionalWithTimeout(ctx, method, params, sid, timeout)
}
func (c *CDPConn) CallOptional(ctx context.Context, method string, params any, session *string) (json.RawMessage, error) {
	return c.CallOptionalWithTimeout(ctx, method, params, session, CDPCallTimeout)
}
func (c *CDPConn) CallOptionalWithTimeout(ctx context.Context, method string, params any, session *string, timeout time.Duration) (json.RawMessage, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	id := c.next.Add(1)
	ch := make(chan pipeResult, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, closedCDP()
	}
	if len(c.pending) >= CDPQueueMessages {
		c.mu.Unlock()
		return nil, &browser.CDPError{Kind: browser.CDPProtocol, Message: "browser command capacity exceeded; retry shortly"}
	}
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	if !c.enqueue(BuildCDPCommandOptional(id, method, params, session)) {
		return nil, closedCDP()
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.value, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, &browser.CDPError{Kind: browser.CDPTimeout, Message: method}
	}
}
func (c *CDPConn) Send(method string, params any, session string) {
	var sid *string
	if session != "" {
		sid = &session
	}
	c.SendOptional(method, params, sid)
}
func (c *CDPConn) SendOptional(method string, params any, session *string) {
	id := c.next.Add(1)
	if !c.IsClosed() {
		c.enqueue(BuildCDPCommandOptional(id, method, params, session))
	}
}
func BuildCDPCommand(id uint64, method string, params any, session string) []byte {
	var sid *string
	if session != "" {
		sid = &session
	}
	return BuildCDPCommandOptional(id, method, params, sid)
}
func BuildCDPCommandOptional(id uint64, method string, params any, session *string) []byte {
	o := orderedjson.New()
	o.Set("id", id)
	o.Set("method", method)
	o.Set("params", params)
	if session != nil {
		o.Set("sessionId", *session)
	}
	b, _ := orderedjson.Marshal(o)
	return b
}
func ReadCDPMessage(r *bufio.Reader, limit int) ([]byte, error) {
	var out []byte
	for {
		chunk, e := r.ReadSlice(0)
		terminated := e == nil
		if terminated {
			chunk = chunk[:len(chunk)-1]
		}
		if len(chunk) > limit-len(out) {
			return nil, errors.New("cdp message too large")
		}
		out = append(out, chunk...)
		if terminated {
			return out, nil
		}
		if e != bufio.ErrBufferFull {
			return nil, e
		}
	}
}
func (c *CDPConn) readLoop() {
	defer c.wg.Done()
	defer c.shutdown()
	r := bufio.NewReaderSize(c.read, 1<<16)
	for {
		b, e := ReadCDPMessage(r, CDPMaxMessageBytes)
		if e != nil {
			return
		}
		v, e := orderedjson.Decode(b)
		if e != nil {
			continue
		}
		o, ok := v.(*orderedjson.Object)
		if !ok {
			continue
		}
		if !c.dispatch(o, len(b)) {
			return
		}
	}
}
func (c *CDPConn) dispatch(o *orderedjson.Object, wire int) bool {
	idValue, _ := o.Get("id")
	if n, ok := idValue.(json.Number); ok {
		if id, e := strconv.ParseUint(string(n), 10, 64); e == nil {
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				if value, exists := o.Get("error"); exists {
					b, _ := orderedjson.Marshal(value)
					ch <- pipeResult{err: &browser.CDPError{Kind: browser.CDPProtocol, Message: string(b)}}
				} else {
					value, _ := o.Get("result")
					b, _ := orderedjson.Marshal(value)
					ch <- pipeResult{value: b}
				}
			}
			return true
		}
	}
	methodValue, _ := o.Get("method")
	method, ok := methodValue.(string)
	if !ok {
		return true
	}
	charge := wire*4 + 512
	if !c.eventBudget.take(charge) {
		return false
	}
	params, _ := o.Get("params")
	body, _ := orderedjson.Marshal(params)
	sidValue, _ := o.Get("sessionId")
	sid, present := sidValue.(string)
	event := &CDPEvent{Method: method, Params: body, SessionID: sid, SessionPresent: present, lease: &eventLease{budget: &c.eventBudget, charge: charge}}
	c.mu.Lock()
	route := c.routes[sid]
	c.mu.Unlock()
	if present && route != nil {
		return route.offer(event)
	}
	return c.browser.offer(event)
}
func (c *CDPConn) writeLoop() {
	defer c.wg.Done()
	defer c.shutdown()
	defer func() {
		for {
			select {
			case f := <-c.out:
				c.outBudget.put(f.charge)
			default:
				return
			}
		}
	}()
	for {
		select {
		case <-c.done:
			return
		case f := <-c.out:
			err := writeFrame(c.write, f.data)
			c.outBudget.put(f.charge)
			if err != nil {
				return
			}
		}
	}
}
func writeFrame(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, e := w.Write(b)
		if e != nil {
			return e
		}
		if n <= 0 || n > len(b) {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	n, e := w.Write([]byte{0})
	if e == nil && n != 1 {
		return io.ErrShortWrite
	}
	return e
}
