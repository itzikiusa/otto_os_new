package runwithotto

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"otto/internal/core"
)

type Service struct {
	serviceGitFields
	repo    *Repository
	gitHost RunGitHost
	o       Options
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	closed  bool
	wg      sync.WaitGroup
	once    sync.Once
}

func New(o Options) (*Service, error) {
	if o.Store == nil || o.Proof == nil || !o.Proof.UsesStore(o.Store) || o.Secrets == nil || !filepath.IsAbs(o.DataDir) {
		return nil, core.Error{Kind: core.Internal, Detail: "run service requires same-store proof, secrets and absolute data directory"}
	}
	if o.Lifecycle == nil {
		o.Lifecycle = context.Background()
	}
	o.cloneGitOptions()
	ctx, cancel := context.WithCancel(o.Lifecycle)
	s := &Service{repo: NewRepository(o.Store), o: o, ctx: ctx, cancel: cancel}
	s.initGitHost()
	return s, nil
}
func (s *Service) Repository() *Repository { return s.repo }
func (s *Service) Close() {
	s.once.Do(func() { s.mu.Lock(); s.closed = true; s.cancel(); s.mu.Unlock(); s.wg.Wait() })
}
func (s *Service) admit(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return nil, nil, errors.New("run service closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	s.wg.Add(1)
	op, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return op, func() { stop(); cancel(); s.wg.Done() }, nil
}
