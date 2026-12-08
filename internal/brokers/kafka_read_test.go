package brokers

import (
	"context"
	"fmt"
	"github.com/twmb/franz-go/pkg/kmsg"
	"reflect"
	"sync"
	"testing"
	"time"
)

type kafkaWatermarkFixture struct {
	mu            sync.Mutex
	lows, highs   map[TopicPartition]int64
	fallback      map[TopicPartition]KafkaWatermark
	batchFailure  bool
	batchCalls    int
	fallbackCalls []TopicPartition
}

func TestKafkaOverviewExcludesUnassignedLeadersFromMean(t *testing.T) {
	for _, allUnassigned := range []bool{false, true} {
		t.Run(fmt.Sprint(allUnassigned), func(t *testing.T) {
			var peer *kafkaProtocolPeer
			peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
				switch req.(type) {
				case *kmsg.MetadataRequest:
					md := peer.metadata()
					second := md.Brokers[0]
					second.NodeID = 2
					md.Brokers = append(md.Brokers, second)
					leader := int32(1)
					if allUnassigned {
						leader = -1
					}
					md.Topics[0].Partitions = []kmsg.MetadataResponseTopicPartition{
						{Partition: 0, Leader: leader, Replicas: []int32{1, 2}, ISR: []int32{1, 2}},
						{Partition: 1, Leader: -1, Replicas: []int32{1, 2}},
					}
					return md, nil
				case *kmsg.ListGroupsRequest:
					return kmsg.NewPtrListGroupsResponse(), nil
				}
				return nil, fmt.Errorf("unexpected API %d", req.Key())
			})
			client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			overview, err := client.Overview(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if overview.PartitionCount != 2 {
				t.Fatal(overview)
			}
			if allUnassigned {
				if overview.LeadershipImbalance != nil {
					t.Fatal("source returns None when no known broker leads", *overview.LeadershipImbalance)
				}
			} else if overview.LeadershipImbalance == nil || *overview.LeadershipImbalance != 1 {
				t.Fatal("source computes mean from broker leader counts, excluding leader -1", overview.LeadershipImbalance)
			}
		})
	}
}

func (f *kafkaWatermarkFixture) offsetsFor(ctx context.Context, parts []TopicPartition, which int64) (map[TopicPartition]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batchCalls++
	if f.batchFailure {
		return nil, fmt.Errorf("fixture batch failure")
	}
	if which == -2 {
		return f.lows, nil
	}
	return f.highs, nil
}
func (f *kafkaWatermarkFixture) watermarks(ctx context.Context, key TopicPartition) (KafkaWatermark, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fallbackCalls = append(f.fallbackCalls, key)
	v, ok := f.fallback[key]
	if !ok {
		return KafkaWatermark{}, fmt.Errorf("fixture unavailable")
	}
	return v, nil
}
func TestSourceKafkaWatermarkTwoPassesAndMissingOnlyFallback(t *testing.T) {
	a, b, d := TopicPartition{Topic: "a", Partition: 0}, TopicPartition{Topic: "a", Partition: 1}, TopicPartition{Topic: "b", Partition: 0}
	f := &kafkaWatermarkFixture{lows: map[TopicPartition]int64{a: 2, b: 5}, highs: map[TopicPartition]int64{a: 9}, fallback: map[TopicPartition]KafkaWatermark{b: {Low: 5, High: 12}, d: {Low: 1, High: 4}}}
	got := batchWatermarksUntil(context.Background(), f, []TopicPartition{a, b, d}, time.Now().Add(time.Second))
	if !reflect.DeepEqual(got, map[TopicPartition]KafkaWatermark{a: {Low: 2, High: 9}, b: {Low: 5, High: 12}, d: {Low: 1, High: 4}}) || f.batchCalls != 2 {
		t.Fatal(got, f.batchCalls)
	}
	seen := map[TopicPartition]bool{}
	for _, key := range f.fallbackCalls {
		seen[key] = true
	}
	if len(f.fallbackCalls) != 2 || !seen[b] || !seen[d] || seen[a] {
		t.Fatal(f.fallbackCalls)
	}
	f.fallbackCalls = nil
	f.batchCalls = 0
	got = batchWatermarksUntil(context.Background(), f, []TopicPartition{a}, time.Now().Add(-time.Second))
	if len(got) != 0 || len(f.fallbackCalls) != 0 || f.batchCalls != 0 {
		t.Fatal("expired budget scheduled work")
	}
	if _, e := requiredKafkaWatermark(nil, a); e == nil {
		t.Fatal("missing watermark treated as zero lag")
	}
}

func TestKafkaActualMetadataCountsUseWarmCacheAndTwoListOffsetPasses(t *testing.T) {
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			md := peer.metadata()
			md.Brokers[0].Rack = kmsg.StringPtr("ignored-source-rack")
			md.Topics = append(md.Topics, kmsg.MetadataResponseTopic{Topic: kmsg.StringPtr("__consumer_offsets"), IsInternal: false, Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}}})
			if len(r.Topics) != 0 {
				names := map[string]bool{}
				for _, topic := range r.Topics {
					if topic.Topic != nil {
						names[*topic.Topic] = true
					}
				}
				out := md.Topics[:0]
				for _, topic := range md.Topics {
					if names[*topic.Topic] {
						out = append(out, topic)
					}
				}
				md.Topics = out
			}
			return md, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				target := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(10)
					if p.Timestamp == -2 {
						offset = 2
					}
					target.Partitions = append(target.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, target)
			}
			return out, nil
		case *kmsg.ListGroupsRequest:
			return kmsg.NewPtrListGroupsResponse(), nil
		}
		return nil, fmt.Errorf("unexpected read API %d", req.Key())
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	topics, e := c.ListTopics(context.Background())
	if e != nil || len(topics) != 2 || topics[0].Name != "__consumer_offsets" || !topics[0].Internal || topics[1].MessageCount != -1 {
		t.Fatal(topics, e)
	}
	meta := peer.count(3)
	counts, e := c.TopicsMessageCounts(context.Background(), []string{"fixture", "fixture", "absent"})
	if e != nil || counts["fixture"] != 8 || counts["absent"] != -1 {
		t.Fatal(counts, e)
	}
	if peer.count(3) != meta+1 || peer.count(2) != 2 {
		t.Fatal("cold absent should cost one topic metadata; watermarks two batches", peer.count(3), meta, peer.count(2))
	}
	meta = peer.count(3)
	offsets := peer.count(2)
	counts, e = c.TopicsMessageCounts(context.Background(), []string{"fixture", "absent"})
	if e != nil || counts["fixture"] != 8 || peer.count(3) != meta || peer.count(2) != offsets+2 {
		t.Fatal("warm/negative cache lost", counts, e)
	}
	parts, total, e := c.TopicPartitions(context.Background(), "fixture")
	if e != nil || total != 8 || len(parts) != 1 || parts[0].Low != 2 || parts[0].High != 10 {
		t.Fatal(parts, total, e)
	}
	overview, e := c.Overview(context.Background())
	if e != nil || overview.ControllerID != -1 || len(overview.Brokers) != 1 || overview.Brokers[0].Rack != nil || overview.Brokers[0].IsController || overview.InternalTopicCount != 1 || overview.UnderReplicatedPartitions == nil || *overview.UnderReplicatedPartitions != 0 {
		t.Fatal(overview, e)
	}
}
