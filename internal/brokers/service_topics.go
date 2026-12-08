package brokers

import "context"

func (s *Service) Overview(parent context.Context, id string) (ClusterOverview, error) {
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (ClusterOverview, error) {
		overview, err := g.client.Overview(ctx)
		if err != nil {
			return ClusterOverview{}, err
		}
		if g.tunnel != nil {
			for i := range overview.Brokers {
				broker := &overview.Brokers[i]
				if real, ok := g.tunnel.tunnel.RealEndpoint(uint16(broker.Port)); ok {
					broker.Host = real.Host
					broker.Port = int32(real.Port)
				}
			}
		}
		return overview, nil
	})
}
func (s *Service) TopicDetail(parent context.Context, id, topic string) (TopicDetail, error) {
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (TopicDetail, error) {
		partitions, count, err := g.client.TopicPartitions(ctx, topic)
		if err != nil {
			return TopicDetail{}, err
		}
		configs, err := g.client.TopicConfigs(ctx, topic)
		if err != nil {
			return TopicDetail{}, err
		}
		return TopicDetail{Name: topic, Internal: IsInternalTopic(topic), Partitions: partitions, Configs: configs, MessageCount: count}, nil
	})
}
func (s *Service) TopicStats(parent context.Context, id, topic string) (TopicStats, error) {
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (TopicStats, error) {
		count, err := g.client.TopicMessageCount(ctx, topic)
		if err != nil {
			return TopicStats{}, err
		}
		policies := s.cleanupPolicies(ctx, id, g.client, []string{topic})
		sampler := s.sampler(id)
		sampler.mu.Lock()
		rate := sampler.state.TopicRate(topic, count)
		sampler.mu.Unlock()
		return TopicStats{MessageCount: count, CleanupPolicy: policies[topic], MsgPerSec: rate}, nil
	})
}
func (s *Service) TopicConfigs(parent context.Context, id, topic string) ([]TopicConfigEntry, error) {
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) ([]TopicConfigEntry, error) {
		return g.client.TopicConfigs(ctx, topic)
	})
}
func (s *Service) AlterConfigs(parent context.Context, id, topic string, configs []ConfigKV) ([]TopicConfigEntry, error) {
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) ([]TopicConfigEntry, error) {
		if err := g.client.AlterTopicConfigs(ctx, topic, configs); err != nil {
			return nil, err
		}
		return g.client.TopicConfigs(ctx, topic)
	})
}
func (s *Service) CreateTopic(parent context.Context, id string, req CreateTopicReq) (TopicSummary, error) {
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (TopicSummary, error) {
		if err := g.client.CreateTopic(ctx, req); err != nil {
			return TopicSummary{}, err
		}
		return TopicSummary{Name: req.Name, Partitions: uint64(max(1, req.Partitions)), ReplicationFactor: uint64(max(1, req.ReplicationFactor)), MessageCount: 0, Internal: IsInternalTopic(req.Name)}, nil
	})
}
func (s *Service) DeleteTopic(parent context.Context, id, topic string) error {
	_, err := withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (struct{}, error) {
		return struct{}{}, g.client.DeleteTopic(ctx, topic)
	})
	return err
}
func (s *Service) Produce(parent context.Context, id, topic string, req ProduceReq) (ProduceResp, error) {
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (ProduceResp, error) {
		return g.client.Produce(ctx, topic, req)
	})
}
