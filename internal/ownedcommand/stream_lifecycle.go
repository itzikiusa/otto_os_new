package ownedcommand

import (
	"errors"
	"os"
	"syscall"
)

// PID is diagnostic metadata from this stream's original spawned child. It is
// never an authority to construct a controller or signal a discovered process.
func (s *Stream) PID() int {
	if s == nil || s.lease == nil || s.lease.cmd == nil || s.lease.cmd.Process == nil {
		return 0
	}
	return s.lease.cmd.Process.Pid
}

// RequestTermination gives the original child a graceful flush opportunity.
// The same stream still owns group retirement and sole Wait. A fresh WNOWAIT
// probe must succeed; neither a saved PID nor an exit notification authorizes a
// signal. os.Process.Signal's Wait fence prevents signalling after its own reap.
func (s *Stream) RequestTermination() error {
	if s == nil || s.lease == nil || s.lease.cmd == nil || s.lease.cmd.Process == nil {
		return OwnershipError{errors.New("original stream child unavailable")}
	}
	s.mu.Lock()
	joined := s.nativeJoined
	s.mu.Unlock()
	if joined {
		return nil
	}
	return requestOriginalTermination(s.lease.observe, func() error { return s.lease.cmd.Process.Signal(syscall.SIGTERM) })
}
func requestOriginalTermination(observe func() (bool, error), signal func() error) error {
	if observe == nil || signal == nil {
		return OwnershipError{errors.New("original termination callbacks unavailable")}
	}
	exited, err := observe()
	if err != nil {
		return OwnershipError{err}
	}
	if exited {
		return nil
	}
	err = signal()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	if err != nil {
		return OwnershipError{err}
	}
	return nil
}
