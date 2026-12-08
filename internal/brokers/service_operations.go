package brokers

import (
	"context"
	"errors"
	"sync"
	"time"

	"otto/internal/core"
)

type serviceSampler struct {
	mu    sync.Mutex
	state ClusterMetricState
}

func withServiceLease[T any](parent context.Context, s *Service, id string, fn func(context.Context, *connectionGeneration) (T, error)) (T, error) {
	var zero T
	ctx, done, err := s.operation(parent)
	if err != nil {
		return zero, err
	}
	defer done()
	lease, err := s.clientFor(ctx, id)
	if err != nil {
		return zero, err
	}
	defer lease.Release()
	return fn(ctx, lease.generation)
}
func (s *Service) Test(parent context.Context, id string) (TestClusterResp, error) {
	ctx, done, err := s.operation(parent)
	if err != nil {
		return TestClusterResp{}, err
	}
	defer done()
	gate := s.openLock(id)
	if err = gate.lock(ctx); err != nil {
		return TestClusterResp{}, err
	}
	defer gate.unlock()
	row, err := s.repo.Get(ctx, id)
	if err != nil {
		return TestClusterResp{}, err
	}
	spec, registry, tunnel, err := s.prepare(ctx, row)
	if err != nil {
		return TestClusterResp{}, err
	}
	if registry != nil {
		defer registry.Close()
	}
	if tunnel != nil {
		defer tunnel.release()
	}
	options := s.options.Kafka
	options.Lifecycle = s.ctx
	client, err := ConnectKafka(spec, options)
	if err == nil {
		defer client.Close()
		var result TestClusterResp
		result, err = client.Test(ctx)
		if err == nil {
			return result, nil
		}
	}
	return TestClusterResp{Ok: false, LatencyMS: 0, Message: err.Error(), BrokerCount: 0}, nil
}
func (s *Service) ListTopics(parent context.Context, id string) ([]TopicSummary, error) {
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) ([]TopicSummary, error) {
		return g.client.ListTopics(ctx)
	})
}
func (s *Service) sampler(id string) *serviceSampler {
	s.mu.Lock()
	defer s.mu.Unlock()
	sampler := s.samplers[id]
	if sampler == nil {
		sampler = &serviceSampler{}
		s.samplers[id] = sampler
	}
	return sampler
}
func copyPolicy(value *string) *string {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
func (s *Service) cleanupPolicies(ctx context.Context, id string, client *KafkaClient, topics []string) map[string]*string {
	out := make(map[string]*string, len(topics))
	var misses []string
	s.mu.Lock()
	for _, topic := range topics {
		entry, exists := s.policyCache[cleanupPolicyKey{id, topic}]
		if exists && time.Since(entry.at) < 10*time.Minute {
			out[topic] = copyPolicy(entry.policy)
		} else {
			misses = append(misses, topic)
		}
	}
	s.mu.Unlock()
	if len(misses) > 0 {
		fetched := client.TopicsCleanupPolicy(ctx, misses)
		now := time.Now()
		s.mu.Lock()
		for _, topic := range misses {
			value := fetched[topic]
			s.policyCache[cleanupPolicyKey{id, topic}] = cleanupPolicyEntry{at: now, policy: copyPolicy(value)}
			out[topic] = copyPolicy(value)
		}
		s.mu.Unlock()
	}
	return out
}
func (s *Service) BatchTopicStats(parent context.Context, id string, names []string) (map[string]TopicStats, error) {
	// Source skips profile lookup entirely for an empty request.
	if len(names) == 0 {
		return map[string]TopicStats{}, nil
	}
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (map[string]TopicStats, error) {
		counts, err := g.client.TopicsMessageCounts(ctx, names)
		if err != nil {
			counts = make(map[string]int64, len(names))
			for _, name := range names {
				counts[name] = -1
			}
		}
		rates := make(map[string]*float64, len(names))
		sampler := s.sampler(id)
		sampler.mu.Lock()
		for _, name := range names {
			count, exists := counts[name]
			if !exists {
				count = -1
			}
			rates[name] = sampler.state.TopicRate(name, count)
		}
		sampler.mu.Unlock()
		var reachable []string
		for _, name := range names {
			if count, exists := counts[name]; exists && count >= 0 {
				reachable = append(reachable, name)
			}
		}
		policies := s.cleanupPolicies(ctx, id, g.client, reachable)
		out := make(map[string]TopicStats, len(names))
		for _, name := range names {
			count, exists := counts[name]
			if !exists {
				count = -1
			}
			out[name] = TopicStats{MessageCount: count, CleanupPolicy: policies[name], MsgPerSec: rates[name]}
		}
		return out, nil
	})
}
func (s *Service) groupBlocked(id string) error {
	s.mu.Lock()
	blocked := s.groupDenied[id]
	s.mu.Unlock()
	if blocked {
		return core.Error{Kind: core.Forbidden, Detail: GroupACLDenied}
	}
	return nil
}
func (s *Service) noteGroupResultFor(id string, owner *connectionGeneration, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isCurrentOwnerLocked(id, owner) {
		return
	}
	var problem core.Error
	if errors.As(err, &problem) && problem.Kind == core.Forbidden {
		s.groupDenied[id] = true
	} else if err == nil {
		delete(s.groupDenied, id)
	}
}
func (s *Service) ListGroups(parent context.Context, id string) ([]GroupSummary, error) {
	if err := s.groupBlocked(id); err != nil {
		return nil, err
	}
	var owner *connectionGeneration
	result, err := withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) ([]GroupSummary, error) {
		owner = g
		return g.client.ListGroups(ctx)
	})
	if owner != nil {
		s.noteGroupResultFor(id, owner, err)
	}
	return result, err
}
