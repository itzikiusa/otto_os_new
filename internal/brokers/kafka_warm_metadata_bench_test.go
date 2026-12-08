package brokers

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestOverviewWarmsPartitionCacheForRepeatedWarmMetadataReads(t *testing.T) {
	topics := map[string][]int32{}
	names := cacheNames(12)
	for _, n := range names {
		topics[n] = []int32{0, 1, 2}
	}
	c, all, one := cachePeer(t, topics)

	// Overview fetches full metadata once and warms c.partitions.
	overview, err := c.Overview(context.Background())
	if err != nil || overview.ConsumerGroupCount != 1 {
		t.Fatalf("Overview: consumer groups=%d err=%v", overview.ConsumerGroupCount, err)
	}
	allAfterOverview, oneAfterOverview := all.Load(), one.Load()
	if allAfterOverview != 1 {
		t.Fatalf("expected exactly 1 all-topics metadata fetch from Overview, got %d", allAfterOverview)
	}

	// Follow-up partitionTargets on those 12 topics must hit warm cache with ZERO extra metadata RPCs.
	got, err := c.partitionTargets(context.Background(), names)
	if err != nil || len(got) != 36 {
		t.Fatalf("partitionTargets after Overview: len=%d err=%v", len(got), err)
	}
	if all.Load() != allAfterOverview || one.Load() != oneAfterOverview {
		t.Fatalf("expected zero extra metadata RPCs after Overview warm-up, got all=%d one=%d",
			all.Load()-allAfterOverview, one.Load()-oneAfterOverview)
	}
}

func BenchmarkKafkaWarmMetadataPartitionTargets(b *testing.B) {
	const cachedTopics = 500
	c := &KafkaClient{partitions: make(map[string]kafkaPartitionCacheEntry, cachedTopics)}
	now := time.Now()
	for i := 0; i < cachedTopics; i++ {
		c.partitions[fmt.Sprintf("topic-%03d", i)] = kafkaPartitionCacheEntry{at: now, ids: []int32{0, 1, 2, 3}}
	}
	query := []string{"topic-010", "topic-020", "topic-030", "topic-040", "topic-050"}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := c.partitionTargets(ctx, query)
		if err != nil || len(got) != 20 {
			b.Fatalf("unexpected warm targets: len=%d err=%v", len(got), err)
		}
	}
}
