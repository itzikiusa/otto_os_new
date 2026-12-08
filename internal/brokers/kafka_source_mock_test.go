package brokers

import (
	"context"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
)

// The source librdkafka in-process mock is replaced only at the wire peer:
// six topics, three partitions, ordered kN/v records and independently mutable
// high watermarks. Client caching, batching, selection and decoding stay real.
func sourceMockKafkaPeer(t *testing.T, topicCount int, recordsPerPartition int64) (*kafkaProtocolPeer, *atomic.Int64) {
	t.Helper()
	high := &atomic.Int64{}
	high.Store(recordsPerPartition)
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(request kmsg.Request) (kmsg.Response, error) {
		switch req := request.(type) {
		case *kmsg.MetadataRequest:
			out := peer.metadata()
			out.Topics = nil
			for i := 0; i < topicCount; i++ {
				name := fmt.Sprintf("t%d", i)
				id := kafkaFixtureTopicID
				id[0] = byte(i + 1)
				topic := kmsg.MetadataResponseTopic{Topic: &name, TopicID: id}
				for p := int32(0); p < 3; p++ {
					topic.Partitions = append(topic.Partitions, kmsg.MetadataResponseTopicPartition{Partition: p, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}})
				}
				out.Topics = append(out.Topics, topic)
			}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range req.Topics {
				target := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(0)
					if topic.Topic == "t0" && p.Timestamp != -2 {
						offset = high.Load()
					}
					target.Partitions = append(target.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, target)
			}
			return out, nil
		case *kmsg.FetchRequest:
			out := kmsg.NewPtrFetchResponse()
			for _, topic := range req.Topics {
				target := kmsg.FetchResponseTopic{Topic: topic.Topic, TopicID: topic.TopicID}
				for _, p := range topic.Partitions {
					end := high.Load()
					part := kmsg.FetchResponseTopicPartition{Partition: p.Partition, HighWatermark: end, LastStableOffset: end}
					var records []kmsg.Record
					for offset := p.FetchOffset; offset < end; offset++ {
						records = append(records, kmsg.Record{OffsetDelta: int32(offset - p.FetchOffset), Key: []byte(fmt.Sprintf("k%d", offset*3+int64(p.Partition))), Value: []byte("v")})
					}
					if len(records) > 0 {
						part.RecordBatches = kafkaFixtureBatch(p.FetchOffset, end-1, records)
					}
					target.Partitions = append(target.Partitions, part)
				}
				out.Topics = append(out.Topics, target)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected source mock API %d", request.Key())
	})
	return peer, high
}

func sourceMockKafkaClient(t *testing.T, peer *kafkaProtocolPeer) *KafkaClient {
	t.Helper()
	client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}

func TestSourceKafkaMockConsumeByteBudgetNeverReturnsOversizedRecord(t *testing.T) {
	peer, _ := sourceMockKafkaPeer(t, 1, 1)
	client := sourceMockKafkaClient(t, peer)
	wait, budget := uint64(3000), uint64(1)
	raw, err := client.ConsumeRawFrom(context.Background(), "t0", ConsumeReq{Limit: 3, MaxWaitMS: &wait}, nil, &budget)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw.Messages) != 0 {
		t.Fatal("a record larger than the entire budget must not be copied", raw)
	}
	if !raw.Truncated {
		t.Fatal("oversized record selection was reported complete", raw)
	}
}

func TestSourceKafkaMockConsumeDeadlineReportsUnfinishedSelection(t *testing.T) {
	peer, _ := sourceMockKafkaPeer(t, 1, 1)
	client := sourceMockKafkaClient(t, peer)
	wait := uint64(0)
	raw, err := client.ConsumeRaw(context.Background(), "t0", ConsumeReq{Limit: 3, MaxWaitMS: &wait})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw.Messages) != 0 {
		t.Fatal(raw)
	}
	if !raw.Truncated {
		t.Fatal("deadline before reads must not look complete", raw)
	}
}

func TestSourceKafkaMockClusterCountsAndTailTickRequestBudget(t *testing.T) {
	peer, high := sourceMockKafkaPeer(t, 6, 10)
	client := sourceMockKafkaClient(t, peer)
	names := []string{"t0", "t1", "t2", "t3", "t4", "t5"}
	cold, err := client.TopicsMessageCounts(context.Background(), names)
	if err != nil {
		t.Fatal(err)
	}
	if cold["t0"] != 30 {
		t.Fatal(cold)
	}
	metadata, offsets := peer.count(3), peer.count(2)
	began := time.Now()
	warm, err := client.TopicsMessageCounts(context.Background(), names)
	took := time.Since(began)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(warm, cold) {
		t.Fatal(warm, cold)
	}
	if peer.count(3)-metadata != 0 {
		t.Fatal("warm count refresh fetched metadata")
	}
	if n := peer.count(2) - offsets; n < 1 || n > 2 {
		t.Fatal("18 partitions must cost at most 2 ListOffsets", n)
	}
	if took >= 2*time.Second {
		t.Fatal("warm counts took", took)
	}
	wait := uint64(3000)
	req := ConsumeReq{Limit: 50, MaxWaitMS: &wait}
	first, err := client.ConsumeRawFrom(context.Background(), "t0", req, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Messages) != 30 {
		t.Fatal(len(first.Messages))
	}
	starts := map[int32]int64{}
	for _, p := range first.Partitions {
		starts[p.Partition] = p.High
	}
	high.Store(20)
	metadata, offsets = peer.count(3), peer.count(2)
	began = time.Now()
	budget := MaxConsumeBytes
	tick, err := client.ConsumeRawFrom(context.Background(), "t0", req, starts, &budget)
	took = time.Since(began)
	if err != nil {
		t.Fatal(err)
	}
	if len(tick.Messages) != 30 {
		t.Fatal("tick must return the 30 new messages", len(tick.Messages))
	}
	if n := peer.count(2) - offsets; n < 1 || n > 2 {
		t.Fatal("tail tick needs one batched watermark pass", n)
	}
	if took >= 2*time.Second {
		t.Fatal("tail tick took", took)
	}
	if peer.count(3)-metadata != 0 {
		t.Fatal("warm tail tick fetched topic metadata")
	}
}
