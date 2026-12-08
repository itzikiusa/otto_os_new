package browser

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

type failedHost struct {
	count uint32
	at    time.Time
}
type Service struct {
	primary, fallback Engine
	cache             *PageCache
	mu                sync.Mutex
	denylist          map[string]failedHost
	now               func() time.Time
	retryDelay        time.Duration
}

func NewService(primary, fallback Engine, cache *PageCache) (*Service, error) {
	if primary == nil || fallback == nil {
		return nil, fmt.Errorf("browser: primary and fallback engines are required")
	}
	if cache == nil {
		cache = NewPageCache()
	}
	return &Service{primary: primary, fallback: fallback, cache: cache, denylist: map[string]failedHost{}, now: time.Now, retryDelay: 400 * time.Millisecond}, nil
}
func (s *Service) HasSidecar() bool   { return s.primary.OwnsProcess() }
func (s *Service) EngineName() string { return s.primary.Name() }
func (s *Service) denied(host string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.denylist[host]
	return ok && e.count >= 3 && s.now().Sub(e.at) < 10*time.Minute
}
func (s *Service) recordFailure(host string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if e, ok := s.denylist[host]; ok {
		if e.count < ^uint32(0) {
			e.count++
		}
		e.at = now
		s.denylist[host] = e
		return
	}
	for k, e := range s.denylist {
		if now.Sub(e.at) >= 10*time.Minute {
			delete(s.denylist, k)
		}
	}
	if len(s.denylist) >= 1024 {
		var oldest string
		var at time.Time
		for k, e := range s.denylist {
			if at.IsZero() || e.at.Before(at) {
				oldest = k
				at = e.at
			}
		}
		delete(s.denylist, oldest)
	}
	s.denylist[host] = failedHost{1, now}
}
func (s *Service) Page(ctx context.Context, raw string) (Page, error) {
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	host := hostOf(raw)
	if s.denied(host) || !s.primary.Usable() {
		return s.fallback.FetchPage(ctx, raw)
	}
	page, err := s.primary.FetchPage(ctx, raw)
	var ee *EngineError
	if errors.As(err, &ee) && ee.Kind == Unavailable {
		timer := time.NewTimer(s.retryDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return Page{}, ctx.Err()
		case <-timer.C:
		}
		page, err = s.primary.FetchPage(ctx, raw)
	}
	if err == nil {
		s.mu.Lock()
		delete(s.denylist, host)
		s.mu.Unlock()
		return page, nil
	}
	if errors.As(err, &ee) && ee.Kind == Unavailable {
		s.recordFailure(host)
		return s.fallback.FetchPage(ctx, raw)
	}
	return Page{}, err
}
func (s *Service) PageShared(ctx context.Context, scope, raw string, fresh bool) (Page, error) {
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	key := cacheKey(scope, raw)
	asked := s.cache.now()
	if !fresh {
		if p, ok := s.cache.get(key, time.Time{}); ok {
			return p, nil
		}
	}
	release, err := s.cache.gate(ctx, key)
	if err != nil {
		return Page{}, err
	}
	defer release()
	var newer time.Time
	if fresh {
		newer = asked
	}
	if p, ok := s.cache.get(key, newer); ok {
		return p, nil
	}
	p, err := s.Page(ctx, raw)
	if err == nil {
		s.cache.put(key, p)
	}
	return p, err
}
func (s *Service) InvalidateHost(host string) { s.cache.InvalidateHost(host) }
func (s *Service) Login(ctx context.Context, raw, user, password string) (bool, error) {
	ok, err := s.primary.Login(ctx, raw, user, password)
	s.InvalidateHost(hostOf(raw))
	return ok, err
}
