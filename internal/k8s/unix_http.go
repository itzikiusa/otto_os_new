package k8s

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"otto/internal/core"
	"sync"
	"time"
)

// unixHTTPClient deliberately has no request retry path. A request that reached
// kubectl may have mutated a pod even when its response was lost. net/http's
// Transport retries requests carrying Idempotency-Key, including empty bodies.
// This HTTP/1.1-only socket pool instead gives each request exactly one write.
type unixHTTPClient struct {
	sock             string
	ctx              context.Context
	cancel           context.CancelFunc
	mu               sync.Mutex
	closed           bool
	idle             []*unixHTTPConn
	all              map[*unixHTTPConn]struct{}
	active, watchers sync.WaitGroup
	bodies           map[*unixHTTPBody]struct{}
}
type unixHTTPConn struct {
	net.Conn
	reader   *bufio.Reader
	input    *unixHTTPInput
	idleDone chan error
}

func newUnixHTTPClient(sock string) *unixHTTPClient {
	ctx, cancel := context.WithCancel(context.Background())
	return &unixHTTPClient{sock: sock, ctx: ctx, cancel: cancel, all: make(map[*unixHTTPConn]struct{}), bodies: make(map[*unixHTTPBody]struct{})}
}
func (c *unixHTTPClient) discard(conn *unixHTTPConn) {
	conn.Close()
	c.mu.Lock()
	delete(c.all, conn)
	c.mu.Unlock()
}
func (c *unixHTTPClient) borrow(ctx context.Context) (*unixHTTPConn, error) {
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil, context.Canceled
		}
		n := len(c.idle)
		if n == 0 {
			c.mu.Unlock()
			break
		}
		conn := c.idle[n-1]
		c.idle = c.idle[:n-1]
		c.mu.Unlock()
		// Wake and join the idle EOF watcher before any request uses its reader.
		conn.SetReadDeadline(time.Now())
		err := <-conn.idleDone
		conn.SetReadDeadline(time.Time{})
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() && ctx.Err() == nil {
			return conn, nil
		}
		c.discard(conn)
	}
	raw, err := (&net.Dialer{}).DialContext(ctx, "unix", c.sock)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "kubectl proxy socket: " + err.Error()}
	}
	input := &unixHTTPInput{wire: raw}
	conn := &unixHTTPConn{Conn: raw, reader: bufio.NewReader(input), input: input}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		raw.Close()
		return nil, context.Canceled
	}
	c.all[conn] = struct{}{}
	c.mu.Unlock()
	return conn, nil
}
func (c *unixHTTPClient) release(conn *unixHTTPConn) {
	c.mu.Lock()
	if c.closed || len(c.idle) >= ProxyMaxIdle {
		c.mu.Unlock()
		c.discard(conn)
		return
	}
	conn.idleDone = make(chan error, 1)
	c.watchers.Add(1)
	go func(done chan error) {
		defer c.watchers.Done()
		_, err := conn.reader.Peek(1)
		// Unexpected idle bytes also make the connection unusable.
		done <- err
	}(conn.idleDone)
	c.idle = append(c.idle, conn)
	c.mu.Unlock()
}
func (c *unixHTTPClient) RoundTrip(req *http.Request) (*http.Response, error) {
	return c.roundTrip(req.Context(), func() (*http.Request, error) { return req, nil })
}

// Source request_inner acquires a ready connection before building the URI and
// headers. A build failure closes that unused connection, never sends bytes.
func (c *unixHTTPClient) roundTrip(requestCtx context.Context, build func() (*http.Request, error)) (*http.Response, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, context.Canceled
	}
	c.active.Add(1)
	c.mu.Unlock()
	ctx, cancel := context.WithCancel(requestCtx)
	stopClient := context.AfterFunc(c.ctx, cancel)
	var conn *unixHTTPConn
	var stopConn func() bool
	var cancelDone chan struct{}
	var once sync.Once
	finish := func(reusable bool) {
		once.Do(func() {
			if stopConn != nil && !stopConn() {
				<-cancelDone
			}
			reusable = reusable && ctx.Err() == nil
			stopClient()
			cancel()
			if conn != nil {
				if reusable && requestCtx.Err() == nil && c.ctx.Err() == nil {
					c.release(conn)
				} else {
					c.discard(conn)
				}
			}
			c.active.Done()
		})
	}
	// Cancellation is stopped before returning a connection to the pool; a late
	// callback can therefore never close a subsequent request's socket.
	var err error
	conn, err = c.borrow(ctx)
	if err != nil {
		finish(false)
		return nil, err
	}
	cancelDone = make(chan struct{})
	stopConn = context.AfterFunc(ctx, func() { conn.Close(); close(cancelDone) })
	req, err := build()
	if err != nil {
		finish(false)
		return nil, err
	}
	if err = req.Write(conn); err != nil {
		finish(false)
		return nil, err
	}
	var resp *http.Response
	for {
		resp, err = conn.readResponse(req)
		if err != nil {
			finish(false)
			return nil, err
		}
		if resp.StatusCode < 100 || resp.StatusCode >= 200 || resp.StatusCode == 101 {
			break
		}
		resp.Body.Close()
	}
	body := &unixHTTPBody{body: resp.Body, conn: conn, reusable: !resp.Close && resp.StatusCode != 101}
	body.finish = func(reusable bool) { c.mu.Lock(); delete(c.bodies, body); c.mu.Unlock(); finish(reusable) }
	resp.Body = body
	c.mu.Lock()
	closed := c.closed
	if !closed {
		c.bodies[body] = struct{}{}
	}
	c.mu.Unlock()
	if closed {
		body.Close()
	}
	return resp, nil
}

type unixHTTPBody struct {
	body     io.ReadCloser
	conn     net.Conn
	finish   func(bool)
	reusable bool
	once     sync.Once
}

func (b *unixHTTPBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if err != nil {
		b.once.Do(func() {
			if err != io.EOF {
				b.conn.Close()
			}
			b.body.Close()
			b.finish(err == io.EOF && b.reusable)
		})
	}
	return n, err
}
func (b *unixHTTPBody) Close() error {
	b.once.Do(func() { b.conn.Close(); b.body.Close(); b.finish(false) })
	return nil
}

// Shutdown closes active sockets too, then joins admitted requests and idle
// readers. KubeProxy owns this client exclusively; there are no future callers.
func (c *unixHTTPClient) CloseIdleConnections() {
	c.mu.Lock()
	c.closed = true
	c.cancel()
	for conn := range c.all {
		conn.Close()
	}
	bodies := make([]*unixHTTPBody, 0, len(c.bodies))
	for body := range c.bodies {
		bodies = append(bodies, body)
	}
	c.idle = nil
	c.mu.Unlock()
	for _, body := range bodies {
		body.Close()
	}
	c.active.Wait()
	c.watchers.Wait()
}
