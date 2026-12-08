//go:build darwin || linux

// Package codexapp owns a local Codex app-server stdio connection. It does not
// select an account, authorize a session, retry a turn, or enable a provider.
package codexapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
)

var (
	ErrProtocol       = errors.New("invalid app-server protocol")
	ErrFrameTooLarge  = errors.New("app-server frame exceeds limit")
	ErrBackpressure   = errors.New("app-server incoming queue exhausted")
	ErrPendingLimit   = errors.New("app-server pending request limit reached")
	ErrUnknownRequest = errors.New("app-server request is absent or already answered")
	ErrClosed         = errors.New("app-server connection closed")
)

// Options is trusted constructor input. Env is the complete prepared child
// environment, not overrides to append to the ambient daemon environment.
type Options struct {
	Program       string
	Args          []string
	Dir           string
	Env           []string
	ClientName    string
	ClientVersion string
	// Explicit constructor opt-in. Session/version authority belongs to Manager.
	// False preserves the stable handshake and does not send experimental fields.
	ExperimentalAPI bool
	MaxFrameBytes   int
	MaxPending      int
	IncomingBuffer  int
}

type Message struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("app-server RPC error %d: %s", e.Code, e.Message)
}

// DeliveryError means cancellation/failure happened after a frame may have
// reached the native peer. Callers must reconcile instead of replaying input.
type DeliveryError struct{ Cause error }

func (e *DeliveryError) Error() string {
	return "app-server request delivery is uncertain: " + e.Cause.Error()
}
func (e *DeliveryError) Unwrap() error { return e.Cause }

type reply struct {
	result json.RawMessage
	err    error
}
type serverRequest struct{ responding bool }
type writeResult struct {
	attempted bool
	err       error
}
type writeJob struct {
	acquire func(context.Context) (func(), error)
	ctx     context.Context
	frame   []byte
	done    chan writeResult
}

// Client belongs to exactly one owned process lifetime. The manager must keep
// it behind that session's account, room-control and generation authority.
type Client struct {
	o              Options
	process        *ownedProcess
	ctx            context.Context
	cancel         context.CancelCauseFunc
	mu             sync.Mutex
	cause          error
	nextID         int64
	pending        map[string]chan reply
	serverRequests map[string]*serverRequest
	incoming       chan Message
	writes         chan writeJob
	done           chan struct{}
	stdoutDone     chan struct{}
	workers        sync.WaitGroup
}

func normalizedOptions(o Options) (Options, error) {
	if o.Program == "" || o.Dir == "" || o.ClientName == "" || o.ClientVersion == "" {
		return o, errors.New("app-server requires prepared program, directory and client identity")
	}
	if o.MaxFrameBytes == 0 {
		o.MaxFrameBytes = 4 * 1024 * 1024
	}
	if o.MaxPending == 0 {
		o.MaxPending = 64
	}
	if o.IncomingBuffer == 0 {
		o.IncomingBuffer = 64
	}
	if o.MaxFrameBytes < 128 || o.MaxFrameBytes > 16*1024*1024 || o.MaxPending < 1 || o.MaxPending > 1024 || o.IncomingBuffer < 1 || o.IncomingBuffer > 1024 {
		return o, errors.New("invalid app-server resource limits")
	}
	o.Args = append([]string{}, o.Args...)
	o.Env = append([]string{}, o.Env...)
	return o, nil
}

// Open returns only after initialize succeeded and initialized was written.
// A failed startup always joins the owned process and all IO workers first.
func Open(parent context.Context, o Options) (*Client, error) {
	if parent == nil {
		return nil, errors.New("app-server requires a lifetime context")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	var err error
	o, err = normalizedOptions(o)
	if err != nil {
		return nil, err
	}
	p, err := startOwnedProcess(o)
	if err != nil {
		return nil, err
	}
	life, cancel := context.WithCancelCause(context.Background())
	c := &Client{o: o, process: p, ctx: life, cancel: cancel, pending: make(map[string]chan reply), serverRequests: make(map[string]*serverRequest), incoming: make(chan Message, o.IncomingBuffer), writes: make(chan writeJob, o.MaxPending), done: make(chan struct{}), stdoutDone: make(chan struct{})}
	c.workers.Add(3)
	go c.readStdout()
	go c.drainStderr()
	go c.writeFrames()
	go c.supervise(parent)
	var initialized struct {
		UserAgent string `json:"userAgent"`
	}
	initializeParams := map[string]any{"clientInfo": map[string]string{"name": o.ClientName, "version": o.ClientVersion}}
	if o.ExperimentalAPI {
		initializeParams["capabilities"] = map[string]bool{"experimentalApi": true}
	}
	err = c.Call(parent, "initialize", initializeParams, &initialized)
	if err == nil && initialized.UserAgent == "" {
		err = fmt.Errorf("%w: initialize response lacks user agent", ErrProtocol)
	}
	if err == nil {
		var frame []byte
		frame, err = c.frame(map[string]any{"method": "initialized"})
		if err == nil {
			_, err = c.sendFrame(parent, frame)
		}
	}
	if err == nil {
		err = parent.Err()
	}
	if err == nil {
		err = c.operationError()
	}
	if err != nil {
		c.stop(err)
		<-c.done
		return nil, err
	}
	return c, nil
}

func (c *Client) operationError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cause != nil {
		return c.cause
	}
	if c.ctx.Err() != nil {
		return context.Cause(c.ctx)
	}
	return nil
}

func (c *Client) stop(err error) {
	if err == nil {
		err = ErrClosed
	}
	c.mu.Lock()
	if c.cause != nil {
		c.mu.Unlock()
		return
	}
	c.cause = err
	for id, ch := range c.pending {
		ch <- reply{err: err}
		delete(c.pending, id)
	}
	c.serverRequests = make(map[string]*serverRequest)
	c.mu.Unlock()
	c.cancel(err)
}

func (c *Client) frame(value any) ([]byte, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode app-server frame: %w", err)
	}
	if len(b)+1 > c.o.MaxFrameBytes {
		return nil, ErrFrameTooLarge
	}
	return append(b, '\n'), nil
}

func (c *Client) forget(id string, ch chan reply) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending[id] == ch {
		delete(c.pending, id)
	}
}

func (c *Client) Call(ctx context.Context, method string, params any, result any) error {
	return c.call(ctx, method, params, result, nil)
}

// CallChecked acquires a revocable authority lease on the sole pipe writer.
// The successful lease ends after the write attempt, never after the RPC reply.
func (c *Client) CallChecked(ctx context.Context, method string, params any, result any, acquire func(context.Context) (func(), error)) error {
	if acquire == nil {
		return errors.New("app-server mutating call requires a writer authorization lease")
	}
	return c.call(ctx, method, params, result, acquire)
}
func (c *Client) call(ctx context.Context, method string, params any, result any, acquire func(context.Context) (func(), error)) error {
	if ctx == nil {
		return errors.New("app-server call requires context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if method == "" {
		return fmt.Errorf("%w: empty method", ErrProtocol)
	}
	c.mu.Lock()
	if c.cause != nil {
		err := c.cause
		c.mu.Unlock()
		return err
	}
	if len(c.pending) >= c.o.MaxPending || c.nextID == math.MaxInt64 {
		c.mu.Unlock()
		return ErrPendingLimit
	}
	c.nextID++
	id := fmt.Sprint(c.nextID)
	ch := make(chan reply, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	defer c.forget(id, ch)
	frame, err := c.frame(map[string]any{"id": json.RawMessage(id), "method": method, "params": params})
	if err != nil {
		return err
	}
	attempted, err := c.sendFrameChecked(ctx, frame, acquire)
	if err != nil {
		if attempted {
			return &DeliveryError{Cause: err}
		}
		return err
	}
	finish := func(r reply) error {
		if r.err != nil {
			return r.err
		}
		if result == nil {
			return nil
		}
		if err := json.Unmarshal(r.result, result); err != nil {
			return fmt.Errorf("%w: invalid result for %s", ErrProtocol, method)
		}
		return nil
	}
	// Replies already received take precedence over a simultaneous EOF/exit.
	select {
	case r := <-ch:
		return finish(r)
	default:
	}
	select {
	case r := <-ch:
		return finish(r)
	case <-ctx.Done():
		select {
		case r := <-ch:
			return finish(r)
		default:
		}
		return &DeliveryError{Cause: ctx.Err()}
	case <-c.ctx.Done():
		select {
		case r := <-ch:
			return finish(r)
		default:
		}
		return &DeliveryError{Cause: c.operationError()}
	}
}

// Respond writes one result for a currently registered native server request.
// It cannot be used to forge unsolicited replies or answer one request twice.
// Respond preserves the original unchecked transport surface. Session callers
// use RespondChecked with current human/generation authority at the real writer.
func (c *Client) Respond(ctx context.Context, id json.RawMessage, result any) error {
	return c.RespondChecked(ctx, id, result, nil)
}

// RespondChecked uses the same sole frame writer as CallChecked. Acquiring the
// response claim here prevents concurrent decisions; the writer repeats exact
// request identity/liveness after queued authority acquisition. A typed native
// resolution (or a reused ID with a different request object) accepted before
// that check makes this response stale. No client mutex spans pipe IO.
func (c *Client) RespondChecked(ctx context.Context, id json.RawMessage, result any, acquire func(context.Context) (func(), error)) error {
	if ctx == nil {
		return errors.New("app-server response requires context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := rpcIDKey(id)
	if err != nil {
		return err
	}
	frame, err := c.frame(map[string]any{"id": id, "result": result})
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.cause != nil {
		err := c.cause
		c.mu.Unlock()
		return err
	}
	request, ok := c.serverRequests[key]
	if !ok || request.responding {
		c.mu.Unlock()
		return ErrUnknownRequest
	}
	request.responding = true
	c.mu.Unlock()
	attempted, err := c.sendFrameChecked(ctx, frame, func(writeCtx context.Context) (func(), error) {
		release := func() {}
		if acquire != nil {
			var e error
			release, e = acquire(writeCtx)
			if e != nil {
				return nil, e
			}
			if release == nil {
				return nil, errors.New("app-server writer authority returned no lease")
			}
		}
		c.mu.Lock()
		current, exists := c.serverRequests[key]
		cause := c.cause
		currentRequest := exists && current == request && request.responding
		c.mu.Unlock()
		if cause != nil {
			release()
			return nil, cause
		}
		if !currentRequest {
			release()
			return nil, ErrUnknownRequest
		}
		// The existing writer owns this returned lease until physical write ends.
		// Acquisition context cancellation must not release it early.
		return release, nil
	})
	c.mu.Lock()
	if current := c.serverRequests[key]; current == request {
		if err != nil && !attempted && c.cause == nil {
			request.responding = false
		} else {
			delete(c.serverRequests, key)
		}
	}
	c.mu.Unlock()
	if err != nil && attempted {
		return &DeliveryError{Cause: err}
	}
	return err
}

func (c *Client) sendFrame(ctx context.Context, frame []byte) (bool, error) {
	return c.sendFrameChecked(ctx, frame, nil)
}
func (c *Client) sendFrameChecked(ctx context.Context, frame []byte, acquire func(context.Context) (func(), error)) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := c.operationError(); err != nil {
		return false, err
	}
	job := writeJob{ctx: ctx, frame: frame, done: make(chan writeResult, 1), acquire: acquire}
	select {
	case c.writes <- job:
	case <-ctx.Done():
		return false, ctx.Err()
	case <-c.ctx.Done():
		return false, c.operationError()
	}
	select {
	case r := <-job.done:
		return r.attempted, r.err
	case <-ctx.Done():
		select {
		case r := <-job.done:
			return r.attempted, r.err
		default:
		}
		return true, ctx.Err()
	case <-c.ctx.Done():
		select {
		case r := <-job.done:
			return r.attempted, r.err
		default:
		}
		return true, c.operationError()
	}
}

func (c *Client) writeFrames() {
	defer c.workers.Done()
	for {
		select {
		case <-c.ctx.Done():
			return
		case job := <-c.writes:
			if err := c.operationError(); err != nil {
				job.done <- writeResult{err: err}
				continue
			}
			if err := job.ctx.Err(); err != nil {
				job.done <- writeResult{err: err}
				continue
			}
			release, err := c.acquireWriteLease(job)
			if err != nil {
				job.done <- writeResult{err: err}
				continue
			}
			n, err := c.process.stdin.Write(job.frame)
			release()
			if err == nil && n != len(job.frame) {
				err = fmt.Errorf("%w: short app-server write", ErrProtocol)
			}
			job.done <- writeResult{attempted: true, err: err}
			if err != nil {
				c.stop(fmt.Errorf("write app-server stdin: %w", err))
				return
			}
		}
	}
}

func (c *Client) Incoming() <-chan Message { return c.incoming }
func (c *Client) Done() <-chan struct{}    { return c.done }
func (c *Client) Wait() error              { <-c.done; return c.operationError() }
func (c *Client) Close() error             { c.stop(ErrClosed); <-c.done; return nil }

// Caller and client lifetime both cancel authority acquisition. Close waits for
// this sole writer, so no authorization callback remains after Close returns.
func (c *Client) acquireWriteLease(job writeJob) (func(), error) {
	if job.acquire == nil {
		return func() {}, nil
	}
	ctx, cancel := context.WithCancel(job.ctx)
	stop := context.AfterFunc(c.ctx, cancel)
	release, err := job.acquire(ctx)
	stop()
	cancel()
	if err != nil {
		return nil, err
	}
	if release == nil {
		return nil, errors.New("app-server writer authority returned no lease")
	}
	if err = job.ctx.Err(); err == nil {
		err = c.operationError()
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}
