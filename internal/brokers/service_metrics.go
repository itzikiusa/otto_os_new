package brokers

import (
	"context"
	"time"

	"otto/internal/core"
)

func (s *Service) sweepLock(id string) *clusterOpenGate {
	s.mu.Lock()
	defer s.mu.Unlock()
	gate := s.sweepLocks[id]
	if gate == nil {
		gate = newClusterOpenGate()
		s.sweepLocks[id] = gate
	}
	return gate
}
func (s *Service) sweepIfDue(ctx context.Context, gate *clusterOpenGate, state *serviceSampler, generation *connectionGeneration, sweep func(context.Context) (int64, error)) error {
	due := func() bool { state.mu.Lock(); defer state.mu.Unlock(); return state.state.NeedsSweep() }
	if !due() {
		return nil
	}
	if !gate.tryLock() {
		state.mu.Lock()
		cold := state.state.CachedTotal() == nil
		state.mu.Unlock()
		if cold {
			if err := gate.lock(ctx); err != nil {
				return err
			}
			gate.unlock()
		}
		// Source cold waiters don't replay the running sweep's error or start a
		// second sweep; warm waiters return the prior cached result immediately.
		return nil
	}
	if !due() {
		gate.unlock()
		return nil
	}
	var lease *ConnectionLease
	if generation != nil {
		lease = generation.lease()
	}
	result := make(chan error, 1)
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		defer gate.unlock()
		if lease != nil {
			defer lease.Release()
		}
		started := time.Now()
		err := func() (err error) {
			// Rust's spawn_blocking contains a panicking upstream call. Keep the
			// same process isolation property without dumping query/profile data.
			defer func() {
				if recover() != nil {
					err = core.Error{Kind: core.Internal, Detail: "broker task: watermark sweep panicked"}
				}
			}()
			total, err := sweep(s.ctx)
			if err != nil {
				return err
			}
			state.mu.Lock()
			state.state.StoreSweep(total, time.Since(started))
			state.mu.Unlock()
			return nil
		}()
		result <- err
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) Metrics(parent context.Context, id string) (ClusterMetrics, error) {
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (ClusterMetrics, error) {
		state := s.sampler(id)
		if err := s.sweepIfDue(ctx, s.sweepLock(id), state, g, func(lifetime context.Context) (int64, error) { return g.client.TotalMessages(lifetime) }); err != nil {
			return ClusterMetrics{}, err
		}
		var prometheus *string
		if g.metrics != nil && g.metrics.url != "" {
			var socks *string
			if g.tunnel != nil {
				url := g.tunnel.tunnel.SOCKSURL()
				socks = &url
			}
			if text, err := s.metricsHTTP.Scrape(ctx, g.metrics.url, g.metrics.skipVerify, socks); err == nil {
				prometheus = &text
			}
			if ctx.Err() != nil {
				return ClusterMetrics{}, ctx.Err()
			}
		}
		state.mu.Lock()
		result := state.state.BuildCached(prometheus)
		state.mu.Unlock()
		return result, nil
	})
}
