package brokers

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

// kafkaBatchPartitionBarrier observes the actual client boundary after a record
// enters its physical partition batch. Produce may return earlier while topic
// metadata is unresolved, so ManualFlushing alone does not make Flush timing
// deterministic. The callback never blocks the client's partition lock.
type kafkaBatchPartitionBarrier struct {
	expected    int32
	partitioned atomic.Int32
	ready       chan struct{}
}

func (b *kafkaBatchPartitionBarrier) OnProduceRecordPartitioned(_ *kgo.Record, _ int32) {
	if b.partitioned.Add(1) == b.expected {
		close(b.ready)
	}
}

func TestKafkaProducerBatchRecordLimitWireBoundaryAndUnchangedDefault(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cap, n int32
		want   []int32
	}{{"upstream-default", 0, 10001, []int32{10001}}, {"source10000", 10000, 10001, []int32{1, 10000}}, {"one", 1, 2, []int32{1, 1}}, {"small", 3, 4, []int32{1, 3}}} {
		t.Run(tc.name, func(t *testing.T) {
			var peer *kafkaProtocolPeer
			var mu sync.Mutex
			counts := map[int32][]int32{}
			peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
				switch r := req.(type) {
				case *kmsg.MetadataRequest:
					md := peer.metadata()
					second := md.Topics[0].Partitions[0]
					second.Partition = 1
					md.Topics[0].Partitions = append(md.Topics[0].Partitions, second)
					return md, nil
				case *kmsg.ProduceRequest:
					for _, topic := range r.Topics {
						for _, part := range topic.Partitions {
							raw := part.Records
							for len(raw) > 0 {
								if len(raw) < 12 {
									return nil, fmt.Errorf("truncated batch")
								}
								size := int(binary.BigEndian.Uint32(raw[8:12])) + 12
								if size > len(raw) || size < 61 {
									return nil, fmt.Errorf("bad batch length")
								}
								var b kmsg.RecordBatch
								if e := b.ReadFrom(raw[:size]); e != nil {
									return nil, e
								}
								if b.Attributes&7 != 0 || uint32(b.CRC) != crc32.Checksum(raw[21:size], crc32.MakeTable(crc32.Castagnoli)) {
									return nil, fmt.Errorf("batch compression or CRC differs")
								}
								mu.Lock()
								counts[part.Partition] = append(counts[part.Partition], b.NumRecords)
								mu.Unlock()
								raw = raw[size:]
							}
						}
					}
					return kafkaPeerProduceResponse(r), nil
				}
				return nil, fmt.Errorf("unexpected batch boundary API %d", req.Key())
			})
			// Hold wire draining until every original record has reached its actual
			// partition batch, including asynchronous first-topic metadata replay.
			// Production retains its original 5ms linger and has no test hooks.
			partitioned := &kafkaBatchPartitionBarrier{expected: tc.n * 2, ready: make(chan struct{})}
			opts := []kgo.Opt{kgo.SeedBrokers(peer.Address()), kgo.ClientID("otto-brokers"), kgo.DisableIdempotentWrite(), kgo.ProducerBatchCompression(kgo.NoCompression()), kgo.ProducerBatchMaxBytes(1000000), kgo.RecordPartitioner(kgo.ManualPartitioner()), kgo.ManualFlushing(), kgo.WithHooks(partitioned)}
			if tc.cap != 0 {
				opts = append(opts, kgo.ProducerBatchMaxRecords(tc.cap))
			}
			c, e := kgo.NewClient(opts...)
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var ack atomic.Int32
			var deliveryError atomic.Bool
			for i := int32(0); i < tc.n; i++ {
				for p := int32(0); p < 2; p++ {
					c.Produce(ctx, &kgo.Record{Topic: "fixture", Partition: p, Value: []byte{'x'}}, func(_ *kgo.Record, e error) {
						if e != nil {
							deliveryError.Store(true)
						}
						ack.Add(1)
					})
				}
			}
			select {
			case <-partitioned.ready:
			case <-ctx.Done():
				t.Fatalf("original records did not reach physical partition batches before flush: got=%d want=%d: %v", partitioned.partitioned.Load(), tc.n*2, ctx.Err())
			}
			if e = c.Flush(ctx); e != nil {
				t.Fatal(e)
			}
			if ack.Load() != tc.n*2 || deliveryError.Load() {
				t.Fatal("not all actual acks observed", ack.Load(), deliveryError.Load())
			}
			mu.Lock()
			defer mu.Unlock()
			for p := int32(0); p < 2; p++ {
				var total int32
				for _, count := range counts[p] {
					if count <= 0 || tc.cap > 0 && count > tc.cap {
						t.Fatalf("physical partition batch exceeds its positive record ceiling: partition=%d count=%d cap=%d", p, count, tc.cap)
					}
					total += count
				}
				if total != tc.n {
					t.Fatalf("physical partition record count changed: partition=%d got=%d want=%d", p, total, tc.n)
				}
				sort.Slice(counts[p], func(i, j int) bool { return counts[p][i] < counts[p][j] })
				if !reflect.DeepEqual(counts[p], tc.want) {
					t.Fatal("record cap is per physical partition batch", p, counts[p], tc.want)
				}
			}
		})
	}
}
func TestKafkaProducerBatchRecordLimitValidationAndSourceRole(t *testing.T) {
	for _, limit := range []int32{0, -1} {
		if c, e := kgo.NewClient(kgo.ProducerBatchMaxRecords(limit)); e == nil {
			c.Close()
			t.Fatal("explicit nonpositive count accepted", limit)
		}
	}
	for _, limit := range []int32{1, 10000, math.MaxInt32} {
		c, e := kgo.NewClient(kgo.SeedBrokers("127.0.0.1:1"), kgo.ProducerBatchMaxRecords(limit))
		if e != nil {
			t.Fatal(e)
		}
		if c.OptValue(kgo.ProducerBatchMaxRecords) != limit {
			t.Fatal("introspection differs", limit)
		}
		c.Close()
	}
	for _, opts := range [][]kgo.Opt{{kgo.ProducerBatchMaxRecords(3), kgo.StreamingCompression()}, {kgo.StreamingCompression(), kgo.ProducerBatchMaxRecords(3)}} {
		if c, e := kgo.NewClient(opts...); e == nil {
			c.Close()
			t.Fatal("incompatible merge could undo count bound")
		}
	}
	c, e := kgo.NewClient(kgo.SeedBrokers("127.0.0.1:1"))
	if e != nil {
		t.Fatal(e)
	}
	if c.OptValue(kgo.ProducerBatchMaxRecords) != int32(0) {
		t.Fatal("upstream default changed")
	}
	c.Close()
	client := kafkaRuntimeFixture(t)
	producer, e := client.producerClient()
	if e != nil {
		t.Fatal(e)
	}
	if producer.OptValue(kgo.ProducerBatchMaxRecords) != int32(10000) || client.consumer.OptValue(kgo.ProducerBatchMaxRecords) != int32(0) {
		t.Fatal("source bound not restricted to Otto producer")
	}
}
