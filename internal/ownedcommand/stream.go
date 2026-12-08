package ownedcommand

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"otto/internal/gitcmd"
	"otto/internal/sourceexec"
	"sync"
)

// Stream owns the original native child and parent stdio descriptors. The pool
// using it owns its protocol reader/writer/drainer goroutines and must join them
// before releasing their borrowed domain state. Each pipe Close fences and
// joins in-flight I/O calls; no hidden stdout or stderr reader competes with it.
type Stream struct {
	Stdin        io.WriteCloser
	Stdout       io.ReadCloser
	Stderr       io.ReadCloser
	executor     *Executor
	lease        *capture
	pipes        []*ownedPipe
	life         context.Context
	cancel       context.CancelFunc
	mu           sync.Mutex
	attempting   bool
	joined       bool
	nativeJoined bool
	finishOnce   sync.Once
	stopOwner    func() bool
	ownerDone    chan struct{}
	stopIO       func() bool
	ioDone       chan struct{}
	attemptDone  chan struct{}
	result       error
}

// StartStream uses ctx as the server lifetime, not as a readiness request.
// Long-lived stdio has no command deadline or capture consumer: the protocol
// owns both output streams. No shell or ambient host environment is inserted.
func (e *Executor) StartStream(ctx context.Context, c Command) (*Stream, error) {
	if ctx == nil || c.Program == "" || c.Timeout != 0 || c.WaitDelay != 0 || c.Consume != nil || c.IgnoreStderr || c.IgnoreStdout || c.Stderr != nil {
		return nil, errors.New("owned stream requires a lifetime, literal program and unmodified stdio without command timeout")
	}
	e.mu.Lock()
	if e.closed || e.life.Err() != nil {
		e.mu.Unlock()
		return nil, errors.New("owned executor is closed")
	}
	if e.unproved {
		e.mu.Unlock()
		return nil, OwnershipError{errors.New("a retained child lease remains unproved")}
	}
	e.running.Add(1)
	e.mu.Unlock()
	defer e.running.Done()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolved, err := sourceexec.ResolveProgram(c.Program, c.Dir, e.o.Environment)
	if err != nil {
		return nil, OperationError{"spawn", err}
	}
	cmd := exec.Command(resolved, c.Args...)
	cmd.Args[0] = c.Program
	if c.Argv0 != "" {
		cmd.Args[0] = c.Argv0
	}
	cmd.Dir = c.Dir
	cmd.Env = append([]string{}, e.o.Environment...)
	if c.HardenGit {
		gitcmd.Harden(cmd)
	}
	if err = configureChild(cmd); err != nil {
		return nil, OperationError{"spawn", err}
	}
	var files []*os.File
	pipe := func() (*os.File, *os.File, error) {
		r, w, err := os.Pipe()
		if err == nil {
			files = append(files, r, w)
		}
		return r, w, err
	}
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()
	childIn, parentIn, err := pipe()
	if err != nil {
		return nil, OperationError{"stdio", err}
	}
	parentOut, childOut, err := pipe()
	if err != nil {
		return nil, OperationError{"stdio", err}
	}
	parentErr, childErr, err := pipe()
	if err != nil {
		return nil, OperationError{"stdio", err}
	}
	cmd.Stdin = childIn
	cmd.Stdout = childOut
	cmd.Stderr = childErr
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = e.life.Err(); err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, OperationError{"spawn", err}
	}
	// Close only the parent's copies of the child's ends. Parent protocol ends
	// remain owned by the stream even if native cleanup later cannot be proved.
	_ = childIn.Close()
	_ = childOut.Close()
	_ = childErr.Close()
	files = nil
	return e.attachStream(ctx, &capture{cmd: cmd}, parentIn, parentOut, parentErr), nil
}

func (e *Executor) attachStream(parent context.Context, lease *capture, stdin, stdout, stderr *os.File) *Stream {
	life, cancel := context.WithCancel(parent)
	in, out, errout := newOwnedPipe(stdin), newOwnedPipe(stdout), newOwnedPipe(stderr)
	s := &Stream{Stdin: in, Stdout: out, Stderr: errout, executor: e, lease: lease, pipes: []*ownedPipe{in, out, errout}, life: life, cancel: cancel}
	s.ownerDone = make(chan struct{})
	s.ioDone = make(chan struct{})
	s.stopOwner = context.AfterFunc(e.life, func() { defer close(s.ownerDone); s.cancel() })
	s.stopIO = context.AfterFunc(life, func() { defer close(s.ioDone); s.closeIO() })
	lease.stream = s
	e.mu.Lock()
	e.leases[lease] = struct{}{}
	e.streams[s] = struct{}{}
	e.mu.Unlock()
	s.mu.Lock()
	s.startAttemptLocked()
	s.mu.Unlock()
	return s
}
func (s *Stream) closeIO() {
	for _, p := range s.pipes {
		_ = p.Close()
	}
}
func (s *Stream) finishJoined() {
	s.finishOnce.Do(func() {
		s.cancel()
		s.closeIO()
		if !s.stopOwner() {
			<-s.ownerDone
		}
		if !s.stopIO() {
			<-s.ioDone
		}
		s.lease.cleanup()
		s.executor.mu.Lock()
		delete(s.executor.leases, s.lease)
		delete(s.executor.streams, s)
		s.executor.unproved = false
		for lease := range s.executor.leases {
			if lease.failed {
				s.executor.unproved = true
				break
			}
		}
		s.executor.mu.Unlock()
		s.mu.Lock()
		s.joined = true
		s.mu.Unlock()
	})
}
func (s *Stream) startAttemptLocked() {
	s.attempting = true
	s.attemptDone = make(chan struct{})
	done := s.attemptDone
	go func() {
		result := s.lease.join(s.life)
		nativeJoined := s.lease.isJoined()
		if !nativeJoined {
			s.executor.mu.Lock()
			s.lease.failed = true
			s.executor.unproved = true
			s.executor.mu.Unlock()
			s.cancel()
		}
		// A natural exit must leave buffered protocol output readable through EOF.
		// Cancellation/Close, by contrast, closes IO and joins the registered
		// callbacks before native ownership can be published as completely joined.
		if nativeJoined && s.life.Err() != nil {
			s.finishJoined()
		}
		s.mu.Lock()
		s.result = result
		s.nativeJoined = nativeJoined
		s.attempting = false
		close(done)
		s.mu.Unlock()
	}()
}

// Wait observes the current owned attempt. A waiter's deadline never cancels the
// server or authorizes discarding its original native lease.
func (s *Stream) Wait(ctx context.Context) error {
	if ctx == nil {
		return errors.New("stream waiter context is required")
	}
	s.mu.Lock()
	done := s.attemptDone
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

// Close fences IO and cancels the server. Failed native cleanup remains owned;
// a later Close retries that same original lease. Caller timeout only stops
// waiting: the retained attempt continues and must finish before Joined is true.
func (s *Stream) Close(ctx context.Context) error {
	if ctx == nil {
		return errors.New("stream close context is required")
	}
	s.cancel()
	s.closeIO()
	s.mu.Lock()
	if !s.attempting && !s.nativeJoined {
		s.startAttemptLocked()
	}
	done := s.attemptDone
	nativeJoined := s.nativeJoined
	s.mu.Unlock()
	if nativeJoined {
		s.finishJoined()
	}
	select {
	case <-ctx.Done():
		if s.Joined() {
			return nil
		}
		return OwnershipError{ctx.Err()}
	case <-done:
	}
	s.mu.Lock()
	result := s.result
	nativeJoined = s.nativeJoined
	s.mu.Unlock()
	if nativeJoined {
		s.finishJoined()
	}
	if s.Joined() {
		return nil
	}
	if result == nil {
		result = errors.New("stream native ownership remains unproved")
	}
	var unproved OwnershipError
	if errors.As(result, &unproved) {
		return result
	}
	return OwnershipError{result}
}
func (s *Stream) Joined() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.attempting && s.joined
}

// ownedPipe prevents Add/Wait races by fencing admission before closing the
// original descriptor, then joining every admitted Read/Write syscall.
type ownedPipe struct {
	file     *os.File
	mu       sync.Mutex
	closed   bool
	active   sync.WaitGroup
	once     sync.Once
	closeErr error
}

func newOwnedPipe(file *os.File) *ownedPipe { return &ownedPipe{file: file} }
func (p *ownedPipe) enter() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.active.Add(1)
	return true
}
func (p *ownedPipe) Read(b []byte) (int, error) {
	if !p.enter() {
		return 0, os.ErrClosed
	}
	defer p.active.Done()
	return p.file.Read(b)
}
func (p *ownedPipe) Write(b []byte) (int, error) {
	if !p.enter() {
		return 0, os.ErrClosed
	}
	defer p.active.Done()
	return p.file.Write(b)
}
func (p *ownedPipe) Close() error {
	p.once.Do(func() { p.mu.Lock(); p.closed = true; p.mu.Unlock(); p.closeErr = p.file.Close() })
	p.active.Wait()
	return p.closeErr
}
