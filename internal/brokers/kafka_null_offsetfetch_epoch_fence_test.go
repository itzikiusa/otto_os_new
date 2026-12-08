package brokers

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
)

// TestKafkaNullFirstLegacyFallbackPreservesMetadataEpochFence verifies that when
// an in-flight all-topics MetadataResponse is held across a CreateTopic mutation
// under default NULL-first OffsetFetch (connectors-137), the stale response is
// rejected by metadataEpoch AND a subsequent explicit legacy-fallback DescribeGroup
// call (broker v1 OffsetFetch requiring non-null topics) refreshes all-topic metadata
// instead of consulting the rejected stale snapshot.
func TestKafkaNullFirstLegacyFallbackPreservesMetadataEpochFence(t *testing.T) {
	f := newEpochFenceKafkaFixture(t, "orders")
	// Force broker OffsetFetch max version to v1 (legacy broker that does not support NULL topics).
	f.peer.apiMax = map[int16]int16{9: 1}

	var legacyOffsetFetchCalls atomic.Int32
	orig := f.peer.handler
	f.peer.handler = func(req kmsg.Request) (kmsg.Response, error) {
		if of, ok := req.(*kmsg.OffsetFetchRequest); ok {
			legacyOffsetFetchCalls.Add(1)
			resp := kmsg.NewPtrOffsetFetchResponse()
			for _, topic := range of.Topics {
				rt := kmsg.OffsetFetchResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					rt.Partitions = append(rt.Partitions, kmsg.OffsetFetchResponseTopicPartition{
						Partition: p,
						Offset:    5,
					})
				}
				resp.Topics = append(resp.Topics, rt)
			}
			return resp, nil
		}
		if lo, ok := req.(*kmsg.ListOffsetsRequest); ok {
			resp := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range lo.Topics {
				rt := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					rt.Partitions = append(rt.Partitions, kmsg.ListOffsetsResponseTopicPartition{
						Partition: p.Partition,
						Offset:    10,
					})
				}
				resp.Topics = append(resp.Topics, rt)
			}
			return resp, nil
		}
		return orig(req)
	}

	client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: f.peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// Hold the next all-topics MetadataRequest across a CreateTopic mutation.
	f.holdStarted = make(chan struct{})
	f.holdRelease = make(chan struct{})
	f.holdNextAll.Store(true)

	listDone := make(chan error, 1)
	go func() {
		_, err := client.ListTopics(context.Background())
		listDone <- err
	}()

	select {
	case <-f.holdStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for held all-topics metadata request")
	}

	// Mutate while all-topics fetch is in flight -> bumps metadataEpoch & clears allTopicsAt.
	if err := client.CreateTopic(context.Background(), CreateTopicReq{Name: "payments", Partitions: 1, ReplicationFactor: 1}); err != nil {
		t.Fatalf("CreateTopic failed: %v", err)
	}
	close(f.holdRelease)
	if err := <-listDone; err != nil {
		t.Fatalf("held ListTopics failed: %v", err)
	}

	// Verify metadataEpoch rejected stale publication (allTopicsAt MUST remain zero).
	client.mu.Lock()
	stalePublished := !client.allTopicsAt.IsZero()
	client.mu.Unlock()
	if stalePublished {
		t.Fatal("stale all-topics metadata response must not publish allTopicsAt across mutation")
	}

	// Subsequent DescribeGroup on a v1 broker takes the explicit legacy fallback path
	// and MUST fetch fresh all-topics metadata including newly created "payments".
	beforeAll := f.allMetaHits.Load()
	detail, err := client.DescribeGroup(context.Background(), "cg-epoch-legacy")
	if err != nil {
		t.Fatalf("DescribeGroup failed: %v", err)
	}
	if f.allMetaHits.Load() <= beforeAll {
		t.Fatalf("legacy fallback DescribeGroup did not refresh all-topics metadata: before=%d after=%d", beforeAll, f.allMetaHits.Load())
	}
	if legacyOffsetFetchCalls.Load() < 1 {
		t.Fatalf("expected legacy OffsetFetch call on v1 broker, got %d", legacyOffsetFetchCalls.Load())
	}
	seenPayments := false
	for _, off := range detail.Offsets {
		if off.Topic == "payments" {
			seenPayments = true
		}
	}
	if !seenPayments {
		t.Fatalf("expected DescribeGroup legacy fallback to observe newly created 'payments' topic, got %+v", detail.Offsets)
	}
}
