package brokers

import (
	"context"
	"fmt"
	"net"
	"reflect"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

func cacheNames(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("t%d", i)
	}
	return out
}
func cachePeer(t *testing.T, topics map[string][]int32) (*KafkaClient, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	all, one := &atomic.Int32{}, &atomic.Int32{}
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		if _, ok := req.(*kmsg.ListGroupsRequest); ok {
			response := kmsg.NewPtrListGroupsResponse()
			response.Groups = []kmsg.ListGroupsResponseGroup{{Group: "cache-fixture", ProtocolType: "consumer"}}
			return response, nil
		}
		if groups, ok := req.(*kmsg.DescribeGroupsRequest); ok {
			if len(groups.Groups) != 1 || groups.Groups[0] != "cache-fixture" {
				return nil, fmt.Errorf("unexpected cache fixture groups: %v", groups.Groups)
			}
			response := kmsg.NewPtrDescribeGroupsResponse()
			response.Groups = []kmsg.DescribeGroupsResponseGroup{{
				Group: "cache-fixture", State: "Stable", ProtocolType: "consumer", Protocol: "range",
			}}
			return response, nil
		}
		r, ok := req.(*kmsg.MetadataRequest)
		if !ok {
			return nil, fmt.Errorf("unexpected cache fixture API %d", req.Key())
		}
		md := peer.metadata()
		md.Topics = nil
		requested := map[string]bool{}
		if r.Topics == nil {
			all.Add(1)
			for name := range topics {
				requested[name] = true
			}
		} else {
			one.Add(1)
			for _, topic := range r.Topics {
				if topic.Topic != nil {
					requested[*topic.Topic] = true
				}
			}
		}
		for name := range requested {
			ids, found := topics[name]
			if !found {
				continue
			}
			item := kmsg.MetadataResponseTopic{Topic: kmsg.StringPtr(name)}
			for _, p := range ids {
				item.Partitions = append(item.Partitions, kmsg.MetadataResponseTopicPartition{Partition: p, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}})
			}
			md.Topics = append(md.Topics, item)
		}
		return md, nil
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(c.Close)
	return c, all, one
}
func TestSourceKafkaWarmPartitionCacheSkipsAllTopicsMetadata(t *testing.T) {
	topics := map[string][]int32{}
	for _, n := range cacheNames(60) {
		topics[n] = []int32{0, 1, 2}
	}
	c, all, one := cachePeer(t, topics)
	now := time.Now()
	for name, ids := range topics {
		c.partitions[name] = kafkaPartitionCacheEntry{now, ids}
	}
	for i := 0; i < 3; i++ {
		got, e := c.partitionTargets(context.Background(), cacheNames(50))
		if e != nil || len(got) != 150 {
			t.Fatal(len(got), e)
		}
	}
	if all.Load() != 0 {
		t.Fatal("warm cache performed all-topics lookup", all.Load())
	}
	if one.Load() != 0 {
		t.Fatal(one.Load())
	}
}
func TestSourceKafkaPartitionCacheFetchesOnlyMisses(t *testing.T) {
	c, all, one := cachePeer(t, map[string][]int32{"a": {0}, "b": {0, 1}})
	c.partitions["a"] = kafkaPartitionCacheEntry{time.Now(), []int32{0}}
	names := []string{"a", "b", "gone"}
	got, e := c.partitionTargets(context.Background(), names)
	if e != nil {
		t.Fatal(e)
	}
	sort.Slice(got, func(i, j int) bool {
		a, b := got[i], got[j]
		return a.Topic < b.Topic || a.Topic == b.Topic && a.Partition < b.Partition
	})
	if !reflect.DeepEqual(got, []TopicPartition{{Topic: "a", Partition: 0}, {Topic: "b", Partition: 0}, {Topic: "b", Partition: 1}}) {
		t.Fatal(got)
	}
	if one.Load() != 2 {
		t.Fatal(one.Load())
	}
	if _, e = c.partitionTargets(context.Background(), names); e != nil {
		t.Fatal(e)
	}
	if one.Load() != 2 {
		t.Fatal("negative cache missed", one.Load())
	}
	if all.Load() != 0 {
		t.Fatal(all.Load())
	}
	c.forgetPartitions("b")
	if _, e = c.partitionTargets(context.Background(), names); e != nil {
		t.Fatal(e)
	}
	if one.Load() != 3 {
		t.Fatal("create/delete invalidation failed", one.Load())
	}
}
func TestSourceKafkaColdPartitionPageUsesOneAllTopicsPassAndExpires(t *testing.T) {
	topics := map[string][]int32{}
	for _, n := range cacheNames(60) {
		topics[n] = []int32{0}
	}
	c, all, one := cachePeer(t, topics)
	page := cacheNames(50)
	got, e := c.partitionTargets(context.Background(), page)
	if e != nil || len(got) != 50 {
		t.Fatal(len(got), e)
	}
	if all.Load() != 1 {
		t.Fatal(all.Load())
	}
	if one.Load() != 0 {
		t.Fatal("cold page did serial lookups", one.Load())
	}
	// Move the stored timestamps61s back instead of advancing a global clock.
	// The next real request proves all50 planned misses are refilled together.
	for name := range topics {
		topics[name] = []int32{1}
	}
	c.mu.Lock()
	for name, entry := range c.partitions {
		entry.at = time.Now().Add(-61 * time.Second)
		c.partitions[name] = entry
	}
	c.mu.Unlock()
	got, e = c.partitionTargets(context.Background(), page)
	if e != nil || len(got) != 50 {
		t.Fatal(len(got), e)
	}
	for _, target := range got {
		if target.Partition != 1 {
			t.Fatal("a stale target survived the full-page expiry", target)
		}
	}
	if all.Load() != 2 || one.Load() != 0 {
		t.Fatal("expired page was not wholly planned as misses", all.Load(), one.Load())
	}
}
func TestSourceKafkaPartitionLookupFailureStopsAfterFirstError(t *testing.T) {
	c := kafkaRuntimeFixture(t)
	c.consumer.Close()
	var dials atomic.Int32
	// Source MetaMock.fail returns immediately. Disable only transport retries
	// in this private error peer so a cache lookup is observable as one dial;
	// the production client configuration remains unchanged.
	failed, e := kgo.NewClient(kgo.SeedBrokers("127.0.0.1:1"), kgo.RequestRetries(0), kgo.Dialer(func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, fmt.Errorf("owned fixture broker down")
	}))
	if e != nil {
		t.Fatal(e)
	}
	c.consumer = failed
	c.clients[failed] = struct{}{}
	got, e := c.partitionTargets(context.Background(), cacheNames(3))
	if e == nil {
		t.Fatal("failed lookup became successful partial result", got)
	}
	if dials.Load() != 1 {
		t.Fatal("continued after first lookup error", dials.Load())
	}
	c.partitions["t0"] = kafkaPartitionCacheEntry{time.Now(), []int32{0}}
	got, e = c.partitionTargets(context.Background(), cacheNames(3))
	if e != nil || !reflect.DeepEqual(got, []TopicPartition{{Topic: "t0", Partition: 0}}) {
		t.Fatal(got, e)
	}
}
