package native

import (
	"context"
	"fmt"
	"github.com/twmb/franz-go/pkg/kmsg"
	"hash/crc32"
	"testing"
	"time"
)

func kafkaFixtureBatch(first, last int64, records []kmsg.Record) []byte {
	var bytes []byte
	for _, r := range records {
		// A captured record may already have a multi-byte length varint. Start
		// from the one-byte zero prefix before measuring only its body again.
		r.Length = 0
		wire := r.AppendTo(nil)
		r.Length = int32(len(wire) - 1)
		bytes = r.AppendTo(bytes)
	}
	b := kmsg.RecordBatch{FirstOffset: first, PartitionLeaderEpoch: 0, Magic: 2, LastOffsetDelta: int32(last - first), FirstTimestamp: 1700000000000, MaxTimestamp: 1700000000000, ProducerID: -1, ProducerEpoch: -1, FirstSequence: -1, NumRecords: int32(len(records)), Records: bytes}
	b.Length = int32(49 + len(bytes))
	wire := b.AppendTo(nil)
	b.CRC = int32(crc32.Checksum(wire[21:], crc32.MakeTable(crc32.Castagnoli)))
	return b.AppendTo(nil)
}
func kafkaConsumePeer(t *testing.T, batch []byte, high int64, pause ...time.Duration) *kafkaProtocolPeer {
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				target := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := high
					if p.Timestamp == -2 {
						offset = 0
					}
					target.Partitions = append(target.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, target)
			}
			return out, nil
		case *kmsg.FetchRequest:
			if r.Version >= 13 && r.Topics[0].TopicID != kafkaFixtureTopicID {
				return nil, fmt.Errorf("fetch topic ID differs")
			}
			if len(pause) > 0 {
				time.Sleep(pause[0])
			}
			if r.ReplicaID != -1 || r.MaxBytes != 8*1024*1024 || r.MaxWaitMillis != 500 || r.IsolationLevel != 0 || len(r.Topics) != 1 {
				return nil, fmt.Errorf("source fetch settings differ")
			}
			for _, p := range r.Topics[0].Partitions {
				if p.PartitionMaxBytes != 1024*1024 {
					return nil, fmt.Errorf("per-partition fetch bound differs")
				}
			}
			out := kmsg.NewPtrFetchResponse()
			out.Topics = []kmsg.FetchResponseTopic{{Topic: "fixture", TopicID: kafkaFixtureTopicID, Partitions: []kmsg.FetchResponseTopicPartition{{Partition: 0, HighWatermark: high, LogStartOffset: 0, LastStableOffset: high, RecordBatches: batch}}}}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected consume API %d", req.Key())
	})
	return peer
}

func TestSourceKafkaLatestSplitAndInternalTopics(t *testing.T) {
	m := latestKafkaSplit([]kafkaAvailable{{0, 100}, {1, 100}, {2, 100}}, 30)
	if m[0] != 10 || m[1] != 10 || m[2] != 10 {
		t.Fatal(m)
	}
	m = latestKafkaSplit([]kafkaAvailable{{0, 2}, {1, 100}, {2, 100}}, 30)
	if m[0] != 2 || m[1]+m[2] != 28 {
		t.Fatal(m)
	}
	m = latestKafkaSplit([]kafkaAvailable{{0, 3}, {1, 0}}, 50)
	if m[0] != 3 || m[1] != 0 {
		t.Fatal(m)
	}
	parts := make([]kafkaAvailable, 100)
	for p := range parts {
		parts[p] = kafkaAvailable{int32(p), 1000}
	}
	m = latestKafkaSplit(parts, 50)
	var total int64
	for _, v := range m {
		total += v
	}
	if total != 50 {
		t.Fatal(total)
	}
	if !IsInternalTopic("__consumer_offsets") || !IsInternalTopic("_schemas") || IsInternalTopic("orders") {
		t.Fatal("source internal classification")
	}
}

func TestKafkaActualCompactedFetchEOFAndNullableRawBytes(t *testing.T) {
	batch := kafkaFixtureBatch(0, 4, []kmsg.Record{{OffsetDelta: 1, Key: []byte("k"), Value: nil, Headers: []kmsg.Header{{Key: "x", Value: nil}, {Key: "x", Value: []byte{}}}}, {OffsetDelta: 3, Key: []byte{}, Value: []byte{}}})
	peer := kafkaConsumePeer(t, batch, 5)
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	wait := uint64(500)
	result, e := c.ConsumeRaw(context.Background(), "fixture", ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 10, MaxWaitMS: &wait})
	if e != nil || len(result.Messages) != 2 || result.Incomplete || result.Truncated {
		t.Fatal(result, e)
	}
	a, b := result.Messages[0], result.Messages[1]
	if a.Offset != 1 || a.Key == nil || a.Value != nil || len(a.Headers) != 2 || a.Headers[0].Value != nil || a.Headers[1].Value == nil || b.Offset != 3 || b.Key == nil || b.Value == nil || a.TimestampMS == nil || *a.TimestampMS != 1700000000000 {
		t.Fatal("nullable/raw/timestamp changed", a, b)
	}
	if a.Size != 3 {
		t.Fatal("raw sizes include wire overhead", a.Size)
	}
	if peer.count(1) != 1 {
		t.Fatal("compacted EOF needed extra request", peer.count(1))
	}
	if peer.count(11) != 0 || peer.count(8) != 0 {
		t.Fatal("peek joined or committed")
	}
}

func TestReplayRangeKeepsExactRawBytesAndStopsBeforeCompactionGap(t *testing.T) {
	batch := kafkaFixtureBatch(0, 4, []kmsg.Record{
		{OffsetDelta: 1, Key: []byte{0xff}, Headers: []kmsg.Header{{Key: "x"}, {Key: "x", Value: []byte{}}}},
		{OffsetDelta: 2, Key: []byte{}, Value: []byte{}},
		{OffsetDelta: 4, Value: []byte("outside-selection")},
	})
	peer := kafkaConsumePeer(t, batch, 5)
	client := sourceMockKafkaClient(t, peer)
	partition, wait := int32(0), uint64(1000)
	query := ConsumeReq{
		Partition: &partition, Start: StartPosition{Type: "offset", Offset: 1},
		Limit: 2, MaxWaitMS: &wait,
	}
	dense, err := client.ConsumeReplayRange(t.Context(), "fixture", query)
	if err != nil || dense.Incomplete || len(dense.Messages) != 2 || dense.Scanned != 2 {
		t.Fatal(dense, err)
	}
	first, second := dense.Messages[0], dense.Messages[1]
	if first.Offset != 1 || first.Value != nil || len(first.Key) != 1 || first.Key[0] != 0xff ||
		len(first.Headers) != 2 || first.Headers[0].Value != nil || first.Headers[1].Value == nil ||
		second.Offset != 2 || second.Key == nil || second.Value == nil {
		t.Fatalf("raw bytes changed: %+v, %+v", first, second)
	}

	query.Limit = 3
	sparse, err := client.ConsumeReplayRange(t.Context(), "fixture", query)
	if err != nil || len(sparse.Messages) != 2 || sparse.Scanned != 2 {
		t.Fatal(sparse, err)
	}
	if peer.count(1) != 2 || peer.count(11) != 0 || peer.count(8) != 0 || peer.count(0) != 0 {
		t.Fatal("unexpected fetch count or mutation")
	}
}

func TestKafkaActualFetchBudgetFilterAndNoStalePooledRecords(t *testing.T) {
	batch := kafkaFixtureBatch(0, 2, []kmsg.Record{{OffsetDelta: 0, Key: []byte{255}, Value: []byte("value")}, {OffsetDelta: 1, Key: []byte("b"), Value: []byte("value")}, {OffsetDelta: 2, Key: []byte("c"), Value: []byte("value")}})
	peer := kafkaConsumePeer(t, batch, 3)
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	wait := uint64(500)
	budget := uint64(5)
	req := ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 10, MaxWaitMS: &wait}
	r, e := c.ConsumeRawFrom(context.Background(), "fixture", req, nil, &budget)
	if e != nil || len(r.Messages) != 0 || !r.Truncated || !r.Incomplete {
		t.Fatal("over budget copied record", r, e)
	}
	filter := "�"
	req.KeyFilter = &filter
	r, e = c.ConsumeRaw(context.Background(), "fixture", req)
	if e != nil || len(r.Messages) != 1 || r.Messages[0].Offset != 0 || r.Incomplete {
		t.Fatal("source lossy filter/EOF", r, e)
	}
	req.KeyFilter = nil
	start := map[int32]int64{0: 2}
	r, e = c.ConsumeRawFrom(context.Background(), "fixture", req, start, nil)
	if e != nil || len(r.Messages) != 1 || r.Messages[0].Offset != 2 || r.Incomplete {
		t.Fatal("pooled stale earlier offset", r, e)
	}
	if len(c.groups) != 0 || c.producer != nil {
		t.Fatal("peek initialized unrelated clients")
	}
}

func TestKafkaShortPeekWaitReturnsIncompleteAndJoinsCanceledFetch(t *testing.T) {
	peer := kafkaConsumePeer(t, kafkaFixtureBatch(0, 0, []kmsg.Record{{Value: []byte("late")}}), 1, 500*time.Millisecond)
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	wait := uint64(20)
	began := time.Now()
	result, e := c.ConsumeRaw(context.Background(), "fixture", ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 10, MaxWaitMS: &wait})
	elapsed := time.Since(began)
	if e != nil || len(result.Messages) != 0 || !result.Incomplete || !result.Truncated {
		t.Fatal(result, e)
	}
	if len(result.NextOffsets) != 1 || result.NextOffsets[0] != (PartitionStart{Partition: 0, Offset: 0}) {
		t.Fatal("timeout advanced the continuation cursor", result.NextOffsets)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatal("short waits must not round up to one 250 ms poll", elapsed)
	}
}

func TestKafkaFetchTopicIDsAndLegacyProxyMetadataFallback(t *testing.T) {
	for _, metaMax := range []int16{8, 12} {
		t.Run(fmt.Sprint(metaMax), func(t *testing.T) {
			peer := kafkaConsumePeer(t, kafkaFixtureBatch(0, 0, []kmsg.Record{{Value: []byte("fixture")}}), 1)
			peer.mu.Lock()
			peer.apiMax = map[int16]int16{3: metaMax, 1: 18}
			peer.mu.Unlock()
			c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			wait := uint64(100)
			r, e := c.ConsumeRaw(context.Background(), "fixture", ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 1, MaxWaitMS: &wait})
			if e != nil || len(r.Messages) != 1 || r.Incomplete {
				t.Fatal(r, e)
			}
			peer.mu.Lock()
			defer peer.mu.Unlock()
			found := false
			for _, req := range peer.requests {
				if req.Key() == 1 {
					found = true
					if metaMax == 8 && req.GetVersion() != 12 || metaMax == 12 && req.GetVersion() != 16 {
						t.Fatal("source topic ID fetch negotiation", metaMax, req.GetVersion())
					}
				}
			}
			if !found {
				t.Fatal("no actual Fetch")
			}
		})
	}
}

func TestKafkaFailedFetchDoesNotSpinOrDialStorm(t *testing.T) {
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(1)
					if p.Timestamp == -2 {
						offset = 0
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, row)
			}
			return out, nil
		case *kmsg.FetchRequest:
			out := kmsg.NewPtrFetchResponse()
			out.Topics = []kmsg.FetchResponseTopic{{Topic: "fixture", Partitions: []kmsg.FetchResponseTopicPartition{{Partition: 0, ErrorCode: 29}}}}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected failure fixture API")
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	wait := uint64(30)
	r, e := c.ConsumeRaw(context.Background(), "fixture", ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 1, MaxWaitMS: &wait})
	if e != nil || !r.Incomplete || !r.Truncated {
		t.Fatal(r, e)
	}
	if n := peer.count(1); n > 2 {
		t.Fatal("fetch errors bypass source500ms error backoff", n)
	}
}
