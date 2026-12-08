//go:build darwin || linux

package pty

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type holderResetError struct{ detail string }

func (e *holderResetError) Error() string { return e.detail }
func (e *holderResetError) Unwrap() error { return syscall.ECONNRESET }

var errHolderConnectionReset error = &holderResetError{detail: "pty holder connection lost"}

type deliveryUnknownError struct{}

func (deliveryUnknownError) Error() string {
	return "pty holder connection lost before the input was acknowledged — it may or may not have reached the terminal"
}
func (deliveryUnknownError) Unwrap() error { return syscall.ECONNABORTED }
func isDeliveryUnknown(err error) bool     { return errors.Is(err, syscall.ECONNABORTED) }
func settleSentInput(err error) error {
	if errors.Is(err, syscall.ECONNRESET) {
		return deliveryUnknownError{}
	}
	return err
}

type heldPending struct {
	seq  uint64
	done chan error
}
type heldConn struct {
	path                                                                                   string
	info                                                                                   HolderInfo
	state                                                                                  *processState
	writeMu                                                                                sync.Mutex
	write                                                                                  net.Conn
	pendingMu                                                                              sync.Mutex
	pending                                                                                *heldPending
	seq                                                                                    atomic.Uint64
	detached, closed, exited, terminated, killRequested, releaseRequested, fallbackRunning atomic.Bool
	historyCap                                                                             atomic.Int64
}

func (c *heldConn) send(kind byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.write == nil {
		return &holderResetError{detail: "pty holder connection is being re-established"}
	}
	c.write.SetWriteDeadline(time.Now().Add(holderHandshakeTimeout))
	err := writeFrame(c.write, kind, payload)
	if err != nil {
		c.write.Close()
		c.write = nil
	}
	return err
}
func (c *heldConn) resize(cols, rows uint16) error {
	return c.send(frameResize, encodeGrid(cols, rows))
}
func (c *heldConn) setHistoryCap(lines int) {
	if c.historyCap.Swap(int64(lines)) == int64(lines) {
		return
	}
	payload := make([]byte, 4)
	binary.BigEndian.PutUint32(payload, uint32(min(lines, int(^uint32(0)))))
	if c.send(frameHistoryCap, payload) != nil {
		c.historyCap.Store(0)
	}
}
func (c *heldConn) kill() error {
	if c.terminated.Load() {
		return nil
	}
	c.killRequested.Store(true)
	if c.send(frameKill, nil) != nil {
		c.spawnFallback()
	}
	return nil
}
func (c *heldConn) release() {
	if c.terminated.Load() {
		return
	}
	c.releaseRequested.Store(true)
	if c.send(frameRelease, nil) != nil {
		c.spawnFallback()
	}
}
func (c *heldConn) fallbackDone() bool {
	return c.terminated.Load() || (c.exited.Load() && !c.releaseRequested.Load())
}
func (c *heldConn) spawnFallback() {
	if c.fallbackRunning.Swap(true) {
		return
	}
	go func() {
		defer c.fallbackRunning.Store(false)
		for round := 0; round < 3; round++ {
			if c.fallbackDone() {
				return
			}
			if round > 0 {
				time.Sleep(5 * time.Second)
			}
			if c.terminateFallback() == nil {
				return
			}
		}
	}()
}
func (c *heldConn) terminateFallback() error {
	err := TerminateHolder(c.path)
	if err == nil {
		err = waitHolderGone(c.path, holderTerminateConfirm)
	} else if holderGone(err) {
		err = nil
	}
	if err == nil {
		c.terminated.Store(true)
		c.markExited(-1)
	}
	return err
}
func (c *heldConn) resendRequests() {
	if c.killRequested.Load() {
		_ = c.send(frameKill, nil)
	}
	if c.releaseRequested.Load() {
		_ = c.send(frameRelease, nil)
	}
}
func (c *heldConn) markExited(code int) {
	c.exited.Store(true)
	c.failPending(io.ErrClosedPipe)
	c.state.heldExited(code)
}
func (c *heldConn) dropWriter() { c.writeMu.Lock(); c.write = nil; c.writeMu.Unlock() }
func (c *heldConn) close() {
	c.closed.Store(true)
	c.writeMu.Lock()
	if c.write != nil {
		c.write.Close()
		c.write = nil
	}
	c.writeMu.Unlock()
	c.failPending(io.ErrClosedPipe)
}
func (c *heldConn) failPending(err error) {
	c.pendingMu.Lock()
	pending := c.pending
	c.pending = nil
	c.pendingMu.Unlock()
	if pending != nil {
		pending.done <- err
	}
}
func (c *heldConn) complete(ack InputAck) {
	c.pendingMu.Lock()
	pending := c.pending
	if pending != nil && pending.seq == ack.Seq {
		c.pending = nil
	} else {
		pending = nil
	}
	c.pendingMu.Unlock()
	if pending != nil {
		var err error
		if ack.Error != nil {
			if ack.Closed {
				err = fmt.Errorf("%s: %w", *ack.Error, io.ErrClosedPipe)
			} else {
				err = errors.New(*ack.Error)
			}
		}
		pending.done <- err
	}
}
func (c *heldConn) requestInput(data []byte) error {
	if c.exited.Load() || c.closed.Load() {
		return fmt.Errorf("the process is gone: %w", io.ErrClosedPipe)
	}
	pending := &heldPending{seq: c.seq.Add(1), done: make(chan error, 1)}
	c.pendingMu.Lock()
	c.pending = pending
	c.pendingMu.Unlock()
	payload := make([]byte, 8+len(data))
	binary.BigEndian.PutUint64(payload, pending.seq)
	copy(payload[8:], data)
	if err := c.send(frameInput, payload); err != nil {
		c.pendingMu.Lock()
		if c.pending == pending {
			c.pending = nil
		}
		c.pendingMu.Unlock()
		return &holderResetError{detail: err.Error()}
	}
	return settleSentInput(<-pending.done)
}

type heldWriter struct{ conn *heldConn }

func (w heldWriter) Write(data []byte) (int, error) {
	n := min(len(data), 1<<20)
	if err := w.conn.requestInput(data[:n]); err != nil {
		return 0, err
	}
	return n, nil
}
func (w heldWriter) Flush() error { return nil }

type holderHandshake struct {
	conn       net.Conn
	info       HolderInfo
	cols, rows uint16
	snapshot   []byte
}

func handshakeHolder(path string) (holderHandshake, error) {
	var result holderHandshake
	conn, err := net.DialTimeout("unix", path, holderHandshakeTimeout)
	if err != nil {
		if holderGone(err) {
			_ = os.Remove(path)
			return result, &AdoptError{Kind: AdoptStale}
		}
		return result, &AdoptError{Kind: AdoptFailed, Detail: fmt.Sprintf("connect %s: %v", path, err)}
	}
	failed := func(what string, err error) (holderHandshake, error) {
		conn.Close()
		return result, &AdoptError{Kind: AdoptFailed, Detail: fmt.Sprintf("pty holder %s: %v", what, err)}
	}
	conn.SetDeadline(time.Now().Add(holderHandshakeTimeout))
	if err := writeFrame(conn, frameHello, ourHello()); err != nil {
		return failed("hello", err)
	}
	kind, payload, err := readFrame(conn)
	if err != nil {
		return failed("hello ack", err)
	}
	if kind != frameHelloAck {
		conn.Close()
		return result, &AdoptError{Kind: AdoptFailed, Detail: fmt.Sprintf("pty holder: unexpected frame %#x", kind)}
	}
	if err := json.Unmarshal(payload, &result.info); err != nil {
		return failed("hello ack", err)
	}
	if result.info.ProtoMajor != HolderProtoMajor {
		conn.Close()
		return result, &AdoptError{Kind: AdoptIncompatible, Info: &result.info}
	}
	for {
		kind, payload, err = readFrame(conn)
		if err != nil {
			return failed("snapshot", err)
		}
		if kind == frameSnapshot {
			cols, rows, data, ok := parseGrid(payload)
			if !ok {
				conn.Close()
				return result, &AdoptError{Kind: AdoptFailed, Detail: "pty holder: malformed snapshot"}
			}
			result.cols, result.rows, result.snapshot = cols, rows, append([]byte(nil), data...)
			break
		}
	}
	conn.SetReadDeadline(time.Time{})
	result.conn = conn
	return result, nil
}
func Adopt(path string) (*Handle, error) {
	if err := runtimeSupported(); err != nil {
		return nil, err
	}
	handshake, err := handshakeHolder(path)
	if err != nil {
		return nil, err
	}
	cols, rows := ClampLiveGrid(handshake.cols, handshake.rows)
	m := newMirror(cols, rows, NewRing(DefaultMaxLines, DefaultMaxBytes))
	m.resetTo(cols, rows, handshake.snapshot, true)
	last := handshake.info.LastOutputUnixMS
	now := unixMS()
	if last > 0 && last < now {
		milliseconds := now - last
		maximum := uint64((1<<63 - 1) / int64(time.Millisecond))
		m.backdate(time.Duration(min(milliseconds, maximum)) * time.Millisecond)
	} else {
		m.backdate(0)
	}
	pid := 0
	if handshake.info.ChildPID != nil {
		pid = int(*handshake.info.ChildPID)
	}
	state := &processState{pid: pid, seq: nextSpawn.Add(1), observed: make(chan struct{}), waited: make(chan struct{}), mirror: m, readerDone: make(chan struct{})}
	conn := &heldConn{path: path, info: handshake.info, state: state, write: handshake.conn}
	state.held = conn
	state.input = newInputQueue(heldWriter{conn: conn}, m.echo)
	if handshake.info.Exited != nil {
		conn.exited.Store(true)
		state.heldExited(int(*handshake.info.Exited))
	}
	go conn.readerLoop(handshake.conn)
	return &Handle{state: state}, nil
}
func (c *heldConn) readerLoop(stream net.Conn) {
	defer func() { stream.Close() }()
	for {
		kind, payload, err := readFrame(stream)
		if err == nil {
			switch kind {
			case frameOutput:
				c.state.mirror.feedOwned(payload)
			case frameSnapshot:
				if cols, rows, data, ok := parseGrid(payload); ok {
					c.state.mirror.resetTo(cols, rows, data, false)
				}
			case frameInputAck:
				var ack InputAck
				if json.Unmarshal(payload, &ack) == nil {
					c.complete(ack)
				}
			case frameExited:
				var value map[string]json.RawMessage
				code := int64(-1)
				if json.Unmarshal(payload, &value) == nil {
					_ = json.Unmarshal(value["code"], &code)
				}
				c.markExited(int(int32(code)))
				if !c.detached.Load() {
					c.release()
				}
			case frameSuperseded:
				c.failPending(errHolderConnectionReset)
				c.dropWriter()
				if c.killRequested.Load() && !c.closed.Load() && !c.exited.Load() {
					fresh := c.reconnectOrEnd()
					if fresh == nil {
						return
					}
					stream.Close()
					stream = fresh
					continue
				}
				c.detached.Store(true)
				c.failPending(errHolderConnectionReset)
				c.dropWriter()
				return
			}
			continue
		}
		c.failPending(errHolderConnectionReset)
		if c.closed.Load() || c.detached.Load() || c.exited.Load() {
			return
		}
		c.dropWriter()
		fresh := c.reconnectOrEnd()
		if fresh == nil {
			return
		}
		stream.Close()
		stream = fresh
	}
}
func (c *heldConn) reconnectOrEnd() net.Conn {
	for {
		conn, result := c.reconnect()
		switch result {
		case reconnectConnected:
			return conn
		case reconnectStop:
			return nil
		case reconnectGone:
			c.markExited(-1)
			return nil
		case reconnectUnreachable:
			if c.terminateFallback() == nil {
				return nil
			}
			time.Sleep(5 * time.Second)
		}
	}
}

type reconnectResult uint8

const (
	reconnectConnected reconnectResult = iota
	reconnectGone
	reconnectUnreachable
	reconnectStop
)

func (c *heldConn) reconnect() (net.Conn, reconnectResult) {
	for attempt := 0; attempt < 10; attempt++ {
		if c.closed.Load() || c.detached.Load() || c.exited.Load() {
			return nil, reconnectStop
		}
		if attempt > 0 {
			time.Sleep(300 * time.Millisecond)
		}
		handshake, err := handshakeHolder(c.path)
		if err != nil {
			var adopt *AdoptError
			if errors.As(err, &adopt) && (adopt.Kind == AdoptStale || adopt.Kind == AdoptIncompatible) {
				return nil, reconnectGone
			}
			continue
		}
		samePID := func(a, b *uint32) bool {
			if a == nil || b == nil {
				return a == nil && b == nil
			}
			return *a == *b
		}
		if handshake.info.HolderPID != c.info.HolderPID || !samePID(handshake.info.ChildPID, c.info.ChildPID) {
			handshake.conn.Close()
			return nil, reconnectGone
		}
		c.state.mirror.resetTo(handshake.cols, handshake.rows, handshake.snapshot, false)
		c.writeMu.Lock()
		c.write = handshake.conn
		c.writeMu.Unlock()
		c.resendRequests()
		return handshake.conn, reconnectConnected
	}
	return nil, reconnectUnreachable
}
