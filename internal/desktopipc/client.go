//go:build darwin || linux

package desktopipc

import (
	"context"
	"errors"
	"net"
	"os"
	"otto/internal/processidentity"
	"path/filepath"
	"sync"
	"time"
)

type ClientOptions struct {
	SocketPath        string
	OwnerUID          uint32
	TrustedExecutable Artifact
	Inspector         *processidentity.Inspector
	// Optional original child incarnation from a trusted Go process owner.
	// Copied at entry, never decoded from the IPC protocol or readiness frame.
	ExpectedPeer *processidentity.Basic
}
type Client struct {
	conn   *net.UnixConn
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func Connect(parent context.Context, o ClientOptions) (*Client, error) {
	return connect(parent, o, "OTTO-ACK")
}

// ConnectRegistered requires the distinct collector admission response. The
// transport-only ACK can never satisfy this constructor. Root must still start
// it from a genuine native lifetime; it performs no native capture itself.
func ConnectRegistered(parent context.Context, o ClientOptions) (*Client, error) {
	return connect(parent, o, "OTTO-REG")
}
func connect(parent context.Context, o ClientOptions, acknowledgment string) (out *Client, err error) {
	expectedPeer := copyExpectedPeer(o.ExpectedPeer)
	if parent == nil || o.Inspector == nil || o.SocketPath == "" || !filepath.IsAbs(o.SocketPath) || o.OwnerUID != uint32(os.Getuid()) {
		return nil, ErrUnauthorized
	}
	if err = parent.Err(); err != nil {
		return nil, err
	}
	dir, _, err := privateDirectory(parentOf(o.SocketPath), o.OwnerUID, false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	before, err := socketInfo(o.SocketPath, o.OwnerUID)
	if err != nil {
		return nil, err
	}
	trusted, err := openTrusted(parent, o.TrustedExecutable)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			_ = trusted.file.Close()
		}
	}()
	ctx, cancel := context.WithCancel(parent)
	defer func() {
		if !success {
			cancel()
		}
	}()
	dialer := net.Dialer{Timeout: handshakeTimeout}
	raw, err := dialer.DialContext(ctx, "unix", o.SocketPath)
	if err != nil {
		return nil, err
	}
	c, ok := raw.(*net.UnixConn)
	if !ok {
		_ = raw.Close()
		return nil, ErrUnauthorized
	}
	defer func() {
		if !success {
			_ = c.Close()
		}
	}()
	stopConn := closeOnCancel(ctx, c)
	defer func() {
		if !success {
			stopConn()
		}
	}()
	after, err := socketInfo(o.SocketPath, o.OwnerUID)
	if err != nil || !os.SameFile(before, after) {
		return nil, ErrUnauthorized
	}
	if err = setHandshakeDeadline(ctx, c); err != nil {
		return nil, err
	}
	pid, uid, err := kernelPeer(c)
	if err != nil || uid != o.OwnerUID {
		return nil, ErrUnauthorized
	}
	if _, err = inspectPeer(ctx, o.Inspector, pid, uid, trusted, expectedPeer); err != nil {
		return nil, err
	}
	if err = clientHandshakeKind(c, acknowledgment); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if expectedPeer != nil {
		// The held original child must still be this kernel peer after REG.
		// Matching selected bytes alone cannot adopt another daemon instance.
		if _, err = inspectPeer(ctx, o.Inspector, pid, uid, trusted, expectedPeer); err != nil {
			return nil, err
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = c.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	client := &Client{conn: c, cancel: cancel, done: make(chan struct{})}
	success = true
	go func() {
		defer close(client.done)
		defer trusted.file.Close()
		defer stopConn()
		var unexpected [1]byte
		_, _ = c.Read(unexpected[:])
		cancel()
		_ = c.Close()
	}()
	return client, nil
}
func (c *Client) Done() <-chan struct{} {
	if c == nil || c.done == nil {
		done := make(chan struct{})
		close(done)
		return done
	}
	return c.done
}
func (c *Client) Close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	if ctx == nil {
		return ErrUnauthorized
	}
	if c.conn == nil {
		return errors.New("desktop IPC client is unavailable")
	}
	c.once.Do(func() { c.cancel(); _ = c.conn.Close() })
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) ShutdownComplete() bool {
	if c == nil || c.done == nil {
		return true
	}
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}
