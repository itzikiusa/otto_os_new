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

type Options struct {
	Mode              AcknowledgmentMode
	SocketPath        string
	OwnerUID          uint32
	TrustedExecutable Artifact
	Inspector         *processidentity.Inspector
}
type Server struct {
	ctx         context.Context
	cancel      context.CancelFunc
	options     Options
	trusted     *trustedFile
	endpoint    *endpoint
	gate        chan struct{}
	mu          sync.Mutex
	closed      bool
	connections map[*net.UnixConn]struct{}
	work        sync.WaitGroup
	once        sync.Once
	joined      chan struct{}
	watchDone   chan struct{}
	closeErr    error
}

func Listen(parent context.Context, o Options) (*Server, error) {
	if parent == nil || o.Inspector == nil || o.SocketPath == "" || !filepath.IsAbs(o.SocketPath) || o.OwnerUID != uint32(os.Getuid()) || (o.Mode != TransportOnly && o.Mode != CollectorAdmission) {
		return nil, ErrUnauthorized
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	trusted, err := openTrusted(parent, o.TrustedExecutable)
	if err != nil {
		return nil, err
	}
	endpoint, err := listenEndpoint(o.SocketPath, o.OwnerUID)
	if err != nil {
		_ = trusted.file.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Server{ctx: ctx, cancel: cancel, options: o, trusted: trusted, endpoint: endpoint, gate: make(chan struct{}, 1), connections: map[*net.UnixConn]struct{}{}, joined: make(chan struct{}), watchDone: make(chan struct{})}
	go func() { defer close(s.watchDone); <-ctx.Done(); s.beginClose() }()
	return s, nil
}
func (s *Server) admit(ctx context.Context) (context.Context, func(), error) {
	if ctx == nil {
		return nil, nil, ErrUnauthorized
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, ErrClosed
	}
	s.work.Add(1)
	s.mu.Unlock()
	owned, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() { defer close(done); cancel() })
	return owned, func() {
		if !stop() {
			<-done
		}
		cancel()
		s.work.Done()
	}, nil
}
func (s *Server) accept(ctx context.Context, acknowledge bool) (*VerifiedPeer, error) {
	owned, release, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	select {
	case s.gate <- struct{}{}:
	case <-owned.Done():
		return nil, owned.Err()
	}
	conn, err := s.acceptSocket(owned)
	<-s.gate
	if err != nil {
		if owned.Err() != nil {
			return nil, owned.Err()
		}
		return nil, err
	}
	handedOff := false
	defer func() {
		if !handedOff {
			_ = conn.Close()
			s.mu.Lock()
			delete(s.connections, conn)
			s.mu.Unlock()
		}
	}()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	s.connections[conn] = struct{}{}
	s.mu.Unlock()
	stopConn := closeOnCancel(owned, conn)
	defer stopConn()
	if err = setHandshakeDeadline(owned, conn); err != nil {
		return nil, err
	}
	pid, uid, err := kernelPeer(conn)
	if err != nil || uid != s.options.OwnerUID {
		return nil, ErrUnauthorized
	}
	identity, err := inspectPeer(owned, s.options.Inspector, pid, uid, s.trusted, nil)
	if err != nil {
		return nil, err
	}
	if acknowledge {
		err = serverHandshake(conn)
	} else {
		err = serverChallenge(conn)
	}
	if err != nil {
		if owned.Err() != nil {
			return nil, owned.Err()
		}
		return nil, err
	}
	stopConn()
	if err = owned.Err(); err != nil {
		return nil, err
	}
	if acknowledge {
		err = conn.SetDeadline(time.Time{})
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	peerCtx, cancel := context.WithCancel(s.ctx)
	p := &VerifiedPeer{state: &peerState{ctx: peerCtx, cancel: cancel, inspector: s.options.Inspector, identity: identity, trusted: s.trusted, conn: conn, joined: make(chan struct{})}}
	s.work.Add(1)
	handedOff = true
	s.mu.Unlock()
	go s.watchPeer(p)
	return p, nil
}
func (s *Server) acceptSocket(ctx context.Context) (*net.UnixConn, error) {
	_ = s.endpoint.listener.SetDeadline(time.Time{})
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(done); _ = s.endpoint.listener.SetDeadline(time.Now()) })
	c, err := s.endpoint.listener.AcceptUnix()
	if !stop() {
		<-done
	}
	_ = s.endpoint.listener.SetDeadline(time.Time{})
	if ctx.Err() != nil {
		if c != nil {
			_ = c.Close()
		}
		return nil, ctx.Err()
	}
	return c, err
}
func (s *Server) watchPeer(peer *VerifiedPeer) {
	p := peer.state
	defer s.work.Done()
	var unexpected [1]byte
	_, _ = p.conn.Read(unexpected[:])
	p.revoke()
	_ = p.conn.Close()
	p.work.Wait()
	s.mu.Lock()
	delete(s.connections, p.conn)
	s.mu.Unlock()
	close(p.joined)
}
func (s *Server) beginClose() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.cancel()
		_ = s.endpoint.listener.Close()
		for c := range s.connections {
			_ = c.Close()
		}
		s.mu.Unlock()
		go func() {
			<-s.watchDone
			s.work.Wait()
			s.closeErr = errors.Join(s.endpoint.close(), s.trusted.file.Close())
			close(s.joined)
		}()
	})
}
func (s *Server) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		return ErrUnauthorized
	}
	s.beginClose()
	select {
	case <-s.joined:
		return s.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) ShutdownComplete() bool {
	if s == nil {
		return true
	}
	select {
	case <-s.joined:
		return true
	default:
		return false
	}
}
