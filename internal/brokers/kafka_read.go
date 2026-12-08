package brokers

import (
	"context"
	"fmt"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"math"
	"otto/internal/core"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type KafkaWatermark struct{ Low, High int64 }
type kafkaPartitionCacheEntry struct {
	at  time.Time
	ids []int32
}
type kafkaWatermarkSource interface {
	offsetsFor(context.Context, []TopicPartition, int64) (map[TopicPartition]int64, error)
	watermarks(context.Context, TopicPartition) (KafkaWatermark, error)
}

var kafkaWatermarkSlots = make(chan struct{}, 16)

func batchWatermarksUntil(parent context.Context, source kafkaWatermarkSource, parts []TopicPartition, deadline time.Time) map[TopicPartition]KafkaWatermark {
	out := map[TopicPartition]KafkaWatermark{}
	if len(parts) == 0 || !time.Now().Before(deadline) {
		return out
	}
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	query := func(which int64) map[TopicPartition]int64 {
		if ctx.Err() != nil {
			return nil
		}
		batch, done := context.WithTimeout(ctx, 8*time.Second)
		defer done()
		result, e := source.offsetsFor(batch, parts, which)
		if e != nil {
			return nil
		}
		return result
	}
	lowPromise := make(chan map[TopicPartition]int64, 1)
	go func() { lowPromise <- query(-2) }()
	highs := query(-1)
	lows := <-lowPromise
	missing := []TopicPartition{}
	for _, key := range parts {
		low, lok := lows[key]
		high, hok := highs[key]
		if lok && hok && low >= 0 && high >= 0 {
			out[key] = KafkaWatermark{low, high}
		} else {
			missing = append(missing, key)
		}
	}
	if len(missing) == 0 {
		return out
	}
	var next atomic.Int64
	var mu sync.Mutex
	var wg sync.WaitGroup
scheduling:
	for worker := 0; worker < min(16, len(missing)); worker++ {
		if int(next.Load()) >= len(missing) || ctx.Err() != nil {
			break
		}
		select {
		case kafkaWatermarkSlots <- struct{}{}:
		case <-ctx.Done():
			break scheduling
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-kafkaWatermarkSlots }()
			for {
				if ctx.Err() != nil {
					return
				}
				i := int(next.Add(1) - 1)
				if i >= len(missing) {
					return
				}
				call, done := context.WithTimeout(ctx, 8*time.Second)
				value, e := source.watermarks(call, missing[i])
				done()
				if e == nil {
					mu.Lock()
					out[missing[i]] = value
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return out
}

func (c *KafkaClient) offsetsFor(ctx context.Context, parts []TopicPartition, which int64) (map[TopicPartition]int64, error) {
	return kafkaOffsetsForClient(ctx, c.consumer, parts, which, false)
}
func kafkaOffsetsForClient(ctx context.Context, client *kgo.Client, parts []TopicPartition, which int64, retainInvalid bool) (map[TopicPartition]int64, error) {
	req := kmsg.NewPtrListOffsetsRequest()
	byTopic := map[string]int{}
	for _, key := range parts {
		i, ok := byTopic[key.Topic]
		if !ok {
			i = len(req.Topics)
			byTopic[key.Topic] = i
			req.Topics = append(req.Topics, kmsg.ListOffsetsRequestTopic{Topic: key.Topic})
		}
		p := kmsg.NewListOffsetsRequestTopicPartition()
		p.Partition = key.Partition
		p.Timestamp = which
		p.MaxNumOffsets = 1
		req.Topics[i].Partitions = append(req.Topics[i].Partitions, p)
	}
	out := map[TopicPartition]int64{}
	shards := client.RequestSharded(ctx, req)
	var last error
	for _, shard := range shards {
		if shard.Err != nil {
			last = shard.Err
			continue
		}
		response := shard.Resp.(*kmsg.ListOffsetsResponse)
		for _, topic := range response.Topics {
			for _, p := range topic.Partitions {
				offset := p.Offset
				if response.Version == 0 {
					offset = -1
					if len(p.OldStyleOffsets) > 0 {
						offset = p.OldStyleOffsets[0]
					}
				}
				if retainInvalid || p.ErrorCode == 0 && offset >= 0 {
					out[TopicPartition{Topic: topic.Topic, Partition: p.Partition}] = offset
				}
			}
		}
	}
	if len(out) == 0 && last != nil {
		return out, last
	}
	return out, nil
}
func (c *KafkaClient) watermarks(ctx context.Context, key TopicPartition) (KafkaWatermark, error) {
	lowPromise := make(chan map[TopicPartition]int64, 1)
	go func() { v, _ := c.offsetsFor(ctx, []TopicPartition{key}, -2); lowPromise <- v }()
	highs, _ := c.offsetsFor(ctx, []TopicPartition{key}, -1)
	lows := <-lowPromise
	low, lok := lows[key]
	high, hok := highs[key]
	if !lok || !hok {
		return KafkaWatermark{}, fmt.Errorf("offsets unavailable")
	}
	return KafkaWatermark{low, high}, nil
}
func (c *KafkaClient) BatchWatermarks(parent context.Context, parts []TopicPartition) map[TopicPartition]KafkaWatermark {
	ctx, done, e := c.operation(parent, 16*time.Second)
	if e != nil {
		return map[TopicPartition]KafkaWatermark{}
	}
	defer done()
	return batchWatermarksUntil(ctx, c, parts, time.Now().Add(16*time.Second))
}
func requiredKafkaWatermark(watermarks map[TopicPartition]KafkaWatermark, key TopicPartition) (KafkaWatermark, error) {
	value, ok := watermarks[key]
	if !ok {
		return KafkaWatermark{}, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("offsets unavailable for %s partition %d; retry after the broker recovers", key.Topic, key.Partition)}
	}
	return value, nil
}
func completeKafkaMessageCount(parts []TopicPartition, watermarks map[TopicPartition]KafkaWatermark) (int64, error) {
	var total int64
	for _, key := range parts {
		value, e := requiredKafkaWatermark(watermarks, key)
		if e != nil {
			return 0, e
		}
		total += max(0, value.High-value.Low)
	}
	return total, nil
}

func (c *KafkaClient) currentMetadataEpoch() uint64 {
	c.mu.Lock()
	epoch := c.metadataEpoch
	c.mu.Unlock()
	return epoch
}
func (c *KafkaClient) metadata(parent context.Context, topics []string) (*kmsg.MetadataResponse, uint64, error) {
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return nil, 0, e
	}
	defer done()
	epoch := c.currentMetadataEpoch()
	req := kmsg.NewPtrMetadataRequest()
	if topics != nil {
		req.Topics = make([]kmsg.MetadataRequestTopic, 0, len(topics))
		for _, name := range topics {
			name := name
			req.Topics = append(req.Topics, kmsg.MetadataRequestTopic{Topic: &name})
		}
	}
	response, e := req.RequestWith(ctx, c.consumer)
	if e != nil {
		return nil, 0, kafkaOperationError(e, "Meta data fetch error")
	}
	return response, epoch, nil
}
func (c *KafkaClient) rememberPartitions(epoch uint64, md *kmsg.MetadataResponse) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.metadataEpoch != epoch {
		return
	}
	if c.partitions == nil {
		c.partitions = map[string]kafkaPartitionCacheEntry{}
	}
	c.storePartitionsLocked(md, now)
}
func (c *KafkaClient) rememberTopicPartitions(epoch uint64, topic string, ids []int32) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.metadataEpoch != epoch {
		return
	}
	if c.partitions == nil {
		c.partitions = map[string]kafkaPartitionCacheEntry{}
	}
	c.partitions[topic] = kafkaPartitionCacheEntry{now, ids}
}
func (c *KafkaClient) rememberAllPartitions(epoch uint64, md *kmsg.MetadataResponse) bool {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.metadataEpoch != epoch {
		return false
	}
	c.partitions = make(map[string]kafkaPartitionCacheEntry, len(md.Topics))
	c.storePartitionsLocked(md, now)
	c.allTopicsAt = now
	return true
}
func (c *KafkaClient) storePartitionsLocked(md *kmsg.MetadataResponse, now time.Time) {
	for _, topic := range md.Topics {
		if topic.Topic == nil {
			continue
		}
		ids := make([]int32, len(topic.Partitions))
		for i, p := range topic.Partitions {
			ids[i] = p.Partition
		}
		c.partitions[*topic.Topic] = kafkaPartitionCacheEntry{now, ids}
	}
}
func (c *KafkaClient) warmAllNonInternalPartitions() ([]TopicPartition, bool) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.allTopicsAt.IsZero() || now.Sub(c.allTopicsAt) >= time.Minute {
		return nil, false
	}
	parts := make([]TopicPartition, 0, len(c.partitions))
	for topic, entry := range c.partitions {
		if IsInternalTopic(topic) {
			continue
		}
		for _, p := range entry.ids {
			parts = append(parts, TopicPartition{Topic: topic, Partition: p})
		}
	}
	return parts, true
}
func (c *KafkaClient) forgetPartitions(topic string) {
	c.mu.Lock()
	c.metadataEpoch++
	delete(c.partitions, topic)
	c.allTopicsAt = time.Time{}
	c.mu.Unlock()
}
func (c *KafkaClient) partitionTargets(parent context.Context, topics []string) ([]TopicPartition, error) {
	now := time.Now()
	targets := make([]TopicPartition, 0, len(topics))
	misses := []string{}
	seen := make(map[string]struct{}, len(topics))
	c.mu.Lock()
	for _, topic := range topics {
		if _, dup := seen[topic]; dup {
			continue
		}
		seen[topic] = struct{}{}
		if entry, ok := c.partitions[topic]; ok && now.Sub(entry.at) < time.Minute {
			for _, p := range entry.ids {
				targets = append(targets, TopicPartition{Topic: topic, Partition: p})
			}
		} else {
			if ok {
				delete(c.partitions, topic)
			}
			misses = append(misses, topic)
		}
	}
	if len(misses) > 0 {
		for name, entry := range c.partitions {
			if now.Sub(entry.at) >= time.Minute {
				delete(c.partitions, name)
			}
		}
	}
	c.mu.Unlock()
	if len(misses) > 4 {
		md, epoch, e := c.metadata(parent, nil)
		if e != nil {
			return nil, e
		}
		if c.rememberAllPartitions(epoch, md) {
			c.mu.Lock()
			if !c.closed && c.metadataEpoch == epoch {
				now = time.Now()
				for _, topic := range misses {
					if _, ok := c.partitions[topic]; !ok {
						c.partitions[topic] = kafkaPartitionCacheEntry{at: now, ids: []int32{}}
					}
				}
			}
			c.mu.Unlock()
		}
		byTopic := make(map[string][]int32, len(md.Topics))
		for _, t := range md.Topics {
			if t.Topic == nil {
				continue
			}
			ids := make([]int32, len(t.Partitions))
			for i, p := range t.Partitions {
				ids[i] = p.Partition
			}
			byTopic[*t.Topic] = ids
		}
		for _, topic := range misses {
			for _, p := range byTopic[topic] {
				targets = append(targets, TopicPartition{Topic: topic, Partition: p})
			}
		}
		return targets, nil
	}
	for _, topic := range misses {
		md, epoch, e := c.metadata(parent, []string{topic})
		if e != nil {
			if len(targets) == 0 {
				return nil, e
			}
			break
		}
		ids := []int32{}
		for _, t := range md.Topics {
			if t.Topic != nil && *t.Topic == topic {
				for _, p := range t.Partitions {
					ids = append(ids, p.Partition)
				}
			}
		}
		c.rememberTopicPartitions(epoch, topic, ids)
		for _, p := range ids {
			targets = append(targets, TopicPartition{Topic: topic, Partition: p})
		}
	}
	return targets, nil
}
func IsInternalTopic(name string) bool {
	return len(name) >= 2 && name[:2] == "__" || name == "_schemas" || len(name) >= 9 && name[:9] == "_redpanda"
}
func (c *KafkaClient) ListTopics(ctx context.Context) ([]TopicSummary, error) {
	md, epoch, e := c.metadata(ctx, nil)
	if e != nil {
		return nil, e
	}
	c.rememberAllPartitions(epoch, md)
	out := make([]TopicSummary, 0, len(md.Topics))
	for _, topic := range md.Topics {
		if topic.Topic == nil {
			continue
		}
		var replicas uint64
		for _, p := range topic.Partitions {
			replicas = max(replicas, uint64(len(p.Replicas)))
		}
		out = append(out, TopicSummary{Name: *topic.Topic, Partitions: uint64(len(topic.Partitions)), ReplicationFactor: replicas, MessageCount: -1, Internal: IsInternalTopic(*topic.Topic)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
func (c *KafkaClient) TopicsMessageCounts(ctx context.Context, topics []string) (map[string]int64, error) {
	targets, e := c.partitionTargets(ctx, topics)
	if e != nil {
		return nil, e
	}
	watermarks := c.BatchWatermarks(ctx, targets)
	byTopic := make(map[string][]TopicPartition, len(topics))
	for _, key := range targets {
		byTopic[key.Topic] = append(byTopic[key.Topic], key)
	}
	out := make(map[string]int64, len(topics))
	for _, topic := range topics {
		out[topic] = -1
		if parts := byTopic[topic]; len(parts) > 0 {
			if count, e := completeKafkaMessageCount(parts, watermarks); e == nil {
				out[topic] = count
			}
		}
	}
	return out, nil
}
func (c *KafkaClient) TotalMessages(ctx context.Context) (int64, error) {
	if targets, ok := c.warmAllNonInternalPartitions(); ok {
		return completeKafkaMessageCount(targets, c.BatchWatermarks(ctx, targets))
	}
	md, epoch, e := c.metadata(ctx, nil)
	if e != nil {
		return 0, e
	}
	c.rememberAllPartitions(epoch, md)
	targets := []TopicPartition{}
	for _, topic := range md.Topics {
		if topic.Topic == nil || IsInternalTopic(*topic.Topic) {
			continue
		}
		for _, p := range topic.Partitions {
			targets = append(targets, TopicPartition{Topic: *topic.Topic, Partition: p.Partition})
		}
	}
	return completeKafkaMessageCount(targets, c.BatchWatermarks(ctx, targets))
}
func (c *KafkaClient) TopicMessageCount(ctx context.Context, topic string) (int64, error) {
	md, epoch, e := c.metadata(ctx, []string{topic})
	if e != nil {
		return 0, e
	}
	c.rememberPartitions(epoch, md)
	for _, t := range md.Topics {
		if t.Topic != nil && *t.Topic == topic {
			targets := []TopicPartition{}
			for _, p := range t.Partitions {
				targets = append(targets, TopicPartition{Topic: topic, Partition: p.Partition})
			}
			return completeKafkaMessageCount(targets, c.BatchWatermarks(ctx, targets))
		}
	}
	return 0, core.Error{Kind: core.NotFound, Detail: "topic " + topic}
}
func (c *KafkaClient) TopicPartitions(ctx context.Context, topic string) ([]PartitionInfo, int64, error) {
	md, epoch, e := c.metadata(ctx, []string{topic})
	if e != nil {
		return nil, 0, e
	}
	c.rememberPartitions(epoch, md)
	for _, t := range md.Topics {
		if t.Topic == nil || *t.Topic != topic || len(t.Partitions) == 0 {
			continue
		}
		targets := make([]TopicPartition, len(t.Partitions))
		for i, p := range t.Partitions {
			targets[i] = TopicPartition{Topic: topic, Partition: p.Partition}
		}
		watermarks := c.BatchWatermarks(ctx, targets)
		out := make([]PartitionInfo, 0, len(targets))
		var total int64
		for _, p := range t.Partitions {
			w, e := requiredKafkaWatermark(watermarks, TopicPartition{Topic: topic, Partition: p.Partition})
			if e != nil {
				return nil, 0, e
			}
			count := max(0, w.High-w.Low)
			total += count
			out = append(out, PartitionInfo{ID: p.Partition, Leader: p.Leader, Replicas: append([]int32{}, p.Replicas...), ISR: append([]int32{}, p.ISR...), Low: w.Low, High: w.High, MessageCount: count})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return out, total, nil
	}
	return nil, 0, core.Error{Kind: core.NotFound, Detail: "topic " + topic}
}
func (c *KafkaClient) Overview(ctx context.Context) (ClusterOverview, error) {
	md, epoch, e := c.metadata(ctx, nil)
	if e != nil {
		return ClusterOverview{}, e
	}
	c.rememberAllPartitions(epoch, md)
	out := ClusterOverview{ClusterID: md.ClusterID, ControllerID: -1, Brokers: []BrokerNode{}, TopicCount: uint64(len(md.Topics))}
	leaders := map[int32]uint64{}
	var under uint64
	for _, topic := range md.Topics {
		if topic.Topic != nil && IsInternalTopic(*topic.Topic) {
			out.InternalTopicCount++
		}
		for _, p := range topic.Partitions {
			out.PartitionCount++
			leaders[p.Leader]++
			if len(p.ISR) < len(p.Replicas) {
				under++
			}
		}
	}
	out.UnderReplicatedPartitions = &under
	for _, b := range md.Brokers {
		out.Brokers = append(out.Brokers, BrokerNode{ID: b.NodeID, Host: b.Host, Port: b.Port, PartitionLeaders: leaders[b.NodeID]})
	}
	sort.Slice(out.Brokers, func(i, j int) bool { return out.Brokers[i].ID < out.Brokers[j].ID })
	if len(out.Brokers) >= 2 {
		var leaderCount float64
		for _, b := range out.Brokers {
			leaderCount += float64(b.PartitionLeaders)
		}
		mean := leaderCount / float64(len(out.Brokers))
		if mean > 0 {
			var variance float64
			for _, b := range out.Brokers {
				d := float64(b.PartitionLeaders) - mean
				variance += d * d
			}
			variance /= float64(len(out.Brokers))
			value := math.Round(math.Sqrt(variance)/mean*100) / 100
			out.LeadershipImbalance = &value
		}
	}
	if count, e := c.groupCount(ctx); e == nil {
		out.ConsumerGroupCount = count
	}
	return out, nil
}
