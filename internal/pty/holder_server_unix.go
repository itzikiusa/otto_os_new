//go:build darwin || linux

package pty

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

type holderServer struct {
	handle               *Handle
	request              HolderSpawn
	started              uint64
	orphan, linger       time.Duration
	mu                   sync.Mutex
	generation, active   uint64
	kicks                map[uint64]chan struct{}
	connections          map[net.Conn]struct{}
	lastClient, exitedAt time.Time
	released             atomic.Bool
	wake                 chan struct{}
}

func boundedSeconds(value *uint64, fallback time.Duration) time.Duration {
	if value == nil {
		return fallback
	}
	const max = uint64((1<<63 - 1) / int64(time.Second))
	if *value > max {
		return time.Duration(1<<63 - 1)
	}
	return time.Duration(*value) * time.Second
}
func unixMS() uint64 {
	now := time.Now().UnixMilli()
	if now < 0 {
		return 0
	}
	return uint64(now)
}
func newHolderServer(handle *Handle, request HolderSpawn) *holderServer {
	if request.Meta == nil {
		request.Meta = json.RawMessage("null")
	}
	return &holderServer{handle: handle, request: request, started: unixMS(), orphan: boundedSeconds(request.OrphanTTLSecs, DefaultHolderOrphanTTL), linger: boundedSeconds(request.ExitLingerSecs, DefaultHolderExitLinger), kicks: make(map[uint64]chan struct{}), connections: make(map[net.Conn]struct{}), lastClient: time.Now(), wake: make(chan struct{}, 1)}
}
func (s *holderServer) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *holderServer) claim() (uint64, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	for _, kick := range s.kicks {
		close(kick)
	}
	s.kicks = make(map[uint64]chan struct{})
	kick := make(chan struct{})
	s.kicks[s.generation] = kick
	s.active = s.generation
	return s.generation, kick
}
func (s *holderServer) releaseClaim(generation uint64) {
	s.mu.Lock()
	delete(s.kicks, generation)
	if s.active == generation {
		s.active = 0
		s.lastClient = time.Now()
	}
	s.mu.Unlock()
	s.notify()
}
func (s *holderServer) exitCode() *int32 {
	select {
	case <-s.handle.state.waited:
		code := int32(s.handle.state.code)
		return &code
	default:
		return nil
	}
}
func (s *holderServer) info() HolderInfo {
	cols, rows := s.handle.Size()
	pid := uint32(s.handle.PID())
	now := unixMS()
	age := uint64(max(0, time.Since(s.handle.LastOutputAt()).Milliseconds()))
	last := uint64(0)
	if now > age {
		last = now - age
	}
	return HolderInfo{ProtoMajor: HolderProtoMajor, ProtoMinor: HolderProtoMinor, HolderVersion: holderVersion, HolderPID: uint32(os.Getpid()), ChildPID: &pid, StartedAtMS: s.started, Cols: cols, Rows: rows, Exited: s.exitCode(), Meta: append(json.RawMessage(nil), s.request.Meta...), LastOutputUnixMS: last}
}
func (s *holderServer) shouldExit() bool {
	s.mu.Lock()
	connected := s.active != 0
	lastClient := s.lastClient
	s.mu.Unlock()
	_, err := os.Stat(s.request.Socket)
	reachable := err == nil
	if s.exitCode() != nil {
		s.mu.Lock()
		if s.exitedAt.IsZero() {
			s.exitedAt = time.Now()
		}
		exitedAt := s.exitedAt
		s.mu.Unlock()
		return s.released.Load() || !reachable || (!connected && time.Since(exitedAt) >= s.linger)
	}
	if !connected && (!reachable || time.Since(lastClient) >= s.orphan) {
		_ = s.handle.Kill()
		s.released.Store(true)
	}
	return false
}
func (s *holderServer) serve(listener *net.UnixListener) {
	accepted := make(chan net.Conn)
	stopped := make(chan struct{})
	defer close(stopped)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			select {
			case accepted <- conn:
			case <-stopped:
				conn.Close()
				return
			}
		}
	}()
	defer func() {
		listener.Close()
		s.mu.Lock()
		for conn := range s.connections {
			conn.Close()
		}
		s.mu.Unlock()
	}()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	exit := s.handle.state.waited
	for {
		select {
		case conn := <-accepted:
			s.mu.Lock()
			s.connections[conn] = struct{}{}
			s.mu.Unlock()
			go func() { s.serveClient(conn); s.mu.Lock(); delete(s.connections, conn); s.mu.Unlock() }()
		case <-s.wake:
		case <-exit:
			exit = nil
		case <-tick.C:
		}
		if s.shouldExit() {
			return
		}
	}
}
func (s *holderServer) packet(conn net.Conn, kind byte, payload []byte) error {
	_ = conn.SetWriteDeadline(time.Now().Add(holderHandshakeTimeout))
	return writeFrame(conn, kind, payload)
}
func (s *holderServer) control(kind byte) {
	switch kind {
	case frameKill:
		_ = s.handle.Kill()
	case frameRelease:
		s.released.Store(true)
		s.notify()
	}
}

type holderInput struct {
	seq     uint64
	data    []byte
	barrier chan struct{}
}

func (s *holderServer) inputLoop(ctx context.Context, input *holderQueue[holderInput], acks *holderQueue[InputAck]) {
	defer acks.close()
	for {
		request, ok := input.pop(ctx)
		if !ok {
			return
		}
		if request.barrier != nil {
			close(request.barrier)
			continue
		}
		err := s.handle.WriteAsync(ctx, request.data, 24*time.Hour)
		ack := InputAck{Seq: request.seq, Closed: s.handle.HasExited()}
		if err != nil {
			message := err.Error()
			ack.Error = &message
		}
		if !acks.push(ack) {
			return
		}
	}
}
func (s *holderServer) readClient(conn net.Conn, input *holderQueue[holderInput], superseded *atomic.Bool, done chan<- struct{}) {
	defer close(done)
	defer input.close()
	for {
		kind, payload, err := readFrame(conn)
		if err != nil {
			return
		}
		if superseded.Load() {
			s.control(kind)
			continue
		}
		switch kind {
		case frameInput:
			if len(payload) >= 8 {
				if !input.push(holderInput{seq: binary.BigEndian.Uint64(payload), data: append([]byte(nil), payload[8:]...)}) {
					return
				}
			}
		case frameResize:
			if cols, rows, _, ok := parseGrid(payload); ok {
				_ = s.handle.Resize(cols, rows)
			}
		case frameHistoryCap:
			if len(payload) >= 4 {
				s.handle.SetHistoryCap(int(binary.BigEndian.Uint32(payload)))
			}
		default:
			s.control(kind)
		}
	}
}
func (s *holderServer) serveClient(conn net.Conn) {
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(holderHandshakeTimeout))
	kind, payload, err := readFrame(conn)
	if err != nil || kind != frameHello {
		return
	}
	conn.SetReadDeadline(time.Time{})
	var hello holderHello
	_ = json.Unmarshal(payload, &hello)
	generation, kick := s.claim()
	defer s.releaseClaim(generation)
	info, _ := json.Marshal(s.info())
	if s.packet(conn, frameHelloAck, info) != nil {
		return
	}
	if hello.ProtoMajor != HolderProtoMajor {
		for {
			kind, _, err := readFrame(conn)
			if err != nil {
				return
			}
			s.control(kind)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	input := newHolderQueue[holderInput]()
	acks := newHolderQueue[InputAck]()
	var superseded atomic.Bool
	readerDone := make(chan struct{})
	go s.inputLoop(ctx, input, acks)
	go s.readClient(conn, input, &superseded, readerDone)
	var out *OutputSubscription
	defer func() {
		superseded.Store(true)
		cancel()
		input.close()
		if out != nil {
			out.Close()
		}
		if unixConn, ok := conn.(*net.UnixConn); ok {
			_ = unixConn.CloseWrite()
		}
		timer := time.NewTimer(holderClientDrain)
		defer timer.Stop()
		select {
		case <-readerDone:
		case <-timer.C:
		}
		conn.Close()
	}()
	sendSnapshot := func() error {
		snapshot := s.handle.SnapshotAndSubscribe(EmulatorScrollbackLines)
		if out != nil {
			out.Close()
		}
		out = snapshot.Output
		payload := append(encodeGrid(snapshot.Cols, snapshot.Rows), snapshot.Data...)
		return s.packet(conn, frameSnapshot, payload)
	}
	if sendSnapshot() != nil {
		return
	}
	exit := s.handle.state.waited
	for {
		select {
		case <-kick:
			superseded.Store(true)
			_ = s.packet(conn, frameSuperseded, nil)
			return
		case <-readerDone:
			return
		case <-out.notice():
			data, err := out.TryRecv()
			if _, lagged := err.(*LaggedError); lagged {
				if sendSnapshot() != nil {
					return
				}
				continue
			}
			if err == ErrOutputEmpty {
				continue
			}
			if err != nil {
				return
			}
			if s.packet(conn, frameOutput, data) != nil {
				return
			}
		case <-acks.ready():
			ack, ok := acks.tryPop()
			if !ok {
				continue
			}
			payload, _ := json.Marshal(ack)
			if s.packet(conn, frameInputAck, payload) != nil {
				return
			}
		case <-exit:
			// The shared one-second budget covers both accepted-input settlement and
			// final reader draining. An unfinished writer never gains a success ACK.
			deadline := time.Now().Add(time.Second)
			barrier := make(chan struct{})
			if input.push(holderInput{barrier: barrier}) {
				timer := time.NewTimer(max(0, time.Until(deadline)))
				select {
				case <-barrier:
				case <-timer.C:
				}
				timer.Stop()
			}
			timer := time.NewTimer(max(0, time.Until(deadline)))
			select {
			case <-s.handle.OutputClosed():
			case <-timer.C:
			}
			timer.Stop()
			for {
				data, err := out.TryRecv()
				if _, lagged := err.(*LaggedError); lagged {
					continue
				}
				if err != nil {
					break
				}
				if s.packet(conn, frameOutput, data) != nil {
					return
				}
			}
			for {
				ack, ok := acks.tryPop()
				if !ok {
					break
				}
				payload, _ := json.Marshal(ack)
				if s.packet(conn, frameInputAck, payload) != nil {
					return
				}
			}
			payload, _ := json.Marshal(map[string]int{"code": s.handle.state.code})
			if s.packet(conn, frameExited, payload) != nil {
				return
			}
			exit = nil
			s.notify()
		}
	}
}
