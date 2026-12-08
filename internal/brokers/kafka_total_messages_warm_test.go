package brokers

import (
	"context"
	"testing"

	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestKafkaTotalMessagesReusesWarmEpochFencedSnapshot(t *testing.T) {
	f := newEpochFenceKafkaFixture(t, "orders")
	orig := f.peer.handler
	f.peer.handler = func(req kmsg.Request) (kmsg.Response, error) {
		if lo, ok := req.(*kmsg.ListOffsetsRequest); ok {
			resp := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range lo.Topics {
				rt := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					off := int64(0)
					if p.Timestamp == -1 {
						off = 10
					}
					rt.Partitions = append(rt.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: off})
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

	// Warm all-topic snapshot via ListTopics.
	if _, err := client.ListTopics(context.Background()); err != nil {
		t.Fatal(err)
	}
	beforeMeta := f.allMetaHits.Load()

	// TotalMessages MUST reuse warmAllNonInternalPartitions() with 0 extra all-topics Metadata RPCs.
	total, err := client.TotalMessages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if total != 10 {
		t.Fatalf("TotalMessages = %d, want 10", total)
	}
	if f.allMetaHits.Load() != beforeMeta {
		t.Fatalf("TotalMessages issued redundant all-topics Metadata: before=%d after=%d", beforeMeta, f.allMetaHits.Load())
	}

	// After CreateTopic invalidates allTopicsAt (forgetPartitions), TotalMessages MUST refresh.
	if err := client.CreateTopic(context.Background(), CreateTopicReq{Name: "payments", Partitions: 1, ReplicationFactor: 1}); err != nil {
		t.Fatal(err)
	}
	totalAfter, err := client.TotalMessages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if totalAfter != 20 || f.allMetaHits.Load() <= beforeMeta {
		t.Fatalf("TotalMessages after CreateTopic = %d (meta before=%d after=%d), want 20 with refresh", totalAfter, beforeMeta, f.allMetaHits.Load())
	}
}
