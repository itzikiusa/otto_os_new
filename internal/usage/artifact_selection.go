package usage

import (
	"context"
	"sync"
)

// Selection belongs to the existing source loader and is published as soon as
// Locate returns, before analytics server startup. Consumers never discover a
// second binary or wait for analytics to become enabled/online.
type artifactSelection struct {
	mu     sync.Mutex
	ready  chan struct{}
	known  bool
	binary string
	err    error
}

func (s *artifactSelection) publish(binary string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.binary, s.err = binary, err
	if !s.known {
		s.known = true
		if s.ready != nil {
			close(s.ready)
		}
	}
}
func (s *artifactSelection) wait(ctx context.Context) (string, error) {
	if e := ctx.Err(); e != nil {
		return "", e
	}
	s.mu.Lock()
	if s.known {
		binary, err := s.binary, s.err
		s.mu.Unlock()
		return binary, err
	}
	if s.ready == nil {
		s.ready = make(chan struct{})
	}
	ready := s.ready
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-ready:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.binary, s.err
}

// SelectedClickHouseArtifact returns the already captured source loader choice.
// An offline/disabled analytics server does not revoke a finished client artifact.
func (e *Engine) SelectedClickHouseArtifact(ctx context.Context) (string, error) {
	if e.ctx != nil {
		if err := e.ctx.Err(); err != nil {
			return "", err
		}
		run, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		stop := context.AfterFunc(e.ctx, func() { defer close(done); cancel() })
		defer func() {
			if !stop() {
				<-done
			}
			cancel()
		}()
		return e.selectedArtifact.wait(run)
	}
	return e.selectedArtifact.wait(ctx)
}
