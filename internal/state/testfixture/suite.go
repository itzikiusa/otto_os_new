package testfixture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"otto/internal/state"
)

// FeatureSuite owns a lazy pristine template for a test binary. It neither
// discovers profiles nor shares live stores: callers close their own clones.
// A package TestMain must call Close after its tests and their cleanups finish.
type FeatureSuite struct {
	mu       sync.Mutex
	pool     *Pool
	root     string
	tempRoot string
	err      error
	closed   bool
	closeErr error
}

// NewFeatureSuite captures the test binary's temporary-directory authority
// without creating files or opening a database. Declare it at package scope so
// a caller's t.Setenv(TMPDIR, t.TempDir()) cannot own the suite's template.
func NewFeatureSuite() *FeatureSuite {
	s := &FeatureSuite{tempRoot: os.TempDir()}
	if !filepath.IsAbs(s.tempRoot) {
		cwd, err := os.Getwd()
		if err != nil {
			s.err = err
		} else {
			// Keep raw symlink/.. traversal semantics; do not filepath.Clean.
			s.tempRoot = cwd + string(os.PathSeparator) + s.tempRoot
		}
	}
	return s
}

func (s *FeatureSuite) Clone(ctx context.Context, parent string) (*state.Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("testfixture: feature suite is closed")
	}
	if s.pool == nil && s.err == nil {
		s.root, s.err = os.MkdirTemp(s.tempRoot, "otto-feature-suite-")
		if s.err == nil {
			s.pool, s.err = New(ctx, s.root)
		}
	}
	pool, err := s.pool, s.err
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	store, _, err := pool.Clone(ctx, parent)
	return store, err
}

// Close fences new clones and joins any in-progress template copy through
// Pool.Close. Clones already returned remain owned and usable by their callers.
func (s *FeatureSuite) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.closeErr
	}
	s.closed = true
	if s.pool != nil {
		s.closeErr = s.pool.Close()
	}
	if s.root != "" {
		s.closeErr = errors.Join(s.closeErr, os.RemoveAll(s.root))
	}
	return s.closeErr
}
