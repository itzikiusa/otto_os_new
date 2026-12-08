//go:build darwin || linux

package brokers

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
)

// Additive private performance fixture, not a native Kafka or daemon-RSS gate.
// The peer honors the actual wire response budget over100partitions; it does
// not return100MiB in violation of the requested8MiB to manufacture a failure.
func TestKafkaWidePartitionPrefetchBudgetAndPrivateProcessMeasurement(t *testing.T) {
	payload := make([]byte, 1<<20)
	for i := range payload {
		payload[i] = 'x'
	}
	batch := kafkaFixtureBatch(0, 0, []kmsg.Record{{Value: payload}})
	var peer *kafkaProtocolPeer
	var fetches atomic.Int32
	var wireBytes atomic.Int64
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			md := peer.metadata()
			part := md.Topics[0].Partitions[0]
			md.Topics[0].Partitions = nil
			for p := int32(0); p < 100; p++ {
				copy := part
				copy.Partition = p
				md.Topics[0].Partitions = append(md.Topics[0].Partitions, copy)
			}
			return md, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				target := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(0)
					if p.Timestamp == -1 {
						offset = 1
					}
					target.Partitions = append(target.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, target)
			}
			return out, nil
		case *kmsg.FetchRequest:
			if r.MaxBytes != 8<<20 {
				return nil, fmt.Errorf("fetch response budget changed")
			}
			fetches.Add(1)
			remaining := int(r.MaxBytes) - 100*64
			target := kmsg.FetchResponseTopic{Topic: "fixture", TopicID: kafkaFixtureTopicID}
			for _, p := range r.Topics[0].Partitions {
				if p.PartitionMaxBytes != 1<<20 {
					return nil, fmt.Errorf("partition budget changed")
				}
				part := kmsg.FetchResponseTopicPartition{Partition: p.Partition, HighWatermark: 1, LastStableOffset: 1}
				if p.FetchOffset == 0 && len(batch) <= remaining {
					part.RecordBatches = batch
					remaining -= len(batch)
					wireBytes.Add(int64(len(batch)))
				}
				target.Partitions = append(target.Partitions, part)
			}
			out := kmsg.NewPtrFetchResponse()
			out.Topics = []kmsg.FetchResponseTopic{target}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected prefetch API %d", req.Key())
	})
	client, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	var usageBefore, usageAfter syscall.Rusage
	if e = syscall.Getrusage(syscall.RUSAGE_SELF, &usageBefore); e != nil {
		t.Fatal(e)
	}
	peak := atomic.Uint64{}
	peak.Store(before.HeapAlloc)
	stop, joined := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(joined)
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				for old := peak.Load(); m.HeapAlloc > old; old = peak.Load() {
					if peak.CompareAndSwap(old, m.HeapAlloc) {
						break
					}
				}
			}
		}
	}()
	began := time.Now()
	wait := uint64(3000)
	result, e := client.ConsumeRaw(context.Background(), "fixture", ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 50, MaxWaitMS: &wait})
	elapsed := time.Since(began)
	close(stop)
	<-joined
	runtime.ReadMemStats(&after)
	if after.HeapAlloc > peak.Load() {
		peak.Store(after.HeapAlloc)
	}
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usageAfter); err != nil {
		t.Fatal(err)
	}
	if e != nil || len(result.Messages) != 16 || !result.Truncated || !result.Incomplete || len(result.Partitions) != 100 {
		t.Fatal("wide peek failed response budget", len(result.Messages), result.Truncated, result.Incomplete, len(result.Partitions), e)
	}
	for _, m := range result.Messages {
		if len(m.Value) != 1<<20 || m.Size != 1<<20 {
			t.Fatal("response byte accounting changed", m.Partition, m.Size)
		}
	}
	if fetches.Load() != 3 {
		t.Fatal("response respected8MiB but fetch plan changed", fetches.Load())
	}
	rssScale := int64(1)
	if runtime.GOOS == "linux" {
		rssScale = 1024
	}
	micros := func(v syscall.Timeval) int64 { return v.Sec*1000000 + int64(v.Usec) }
	measurement := map[string]any{"scope": "entire private Go test process including encoded peer and1ms heap sampler; not native broker/daemon", "partitions": 100, "result_payload_bytes": 16 << 20, "fetches": fetches.Load(), "served_record_batch_bytes": wireBytes.Load(), "elapsed_ms": elapsed.Milliseconds(), "cpu_user_us": micros(usageAfter.Utime) - micros(usageBefore.Utime), "cpu_system_us": micros(usageAfter.Stime) - micros(usageBefore.Stime), "heap_before_bytes": before.HeapAlloc, "heap_after_bytes": after.HeapAlloc, "observed_heap_peak_bytes": peak.Load(), "allocated_bytes": after.TotalAlloc - before.TotalAlloc, "process_lifetime_maxrss_before_bytes": usageBefore.Maxrss * rssScale, "process_lifetime_maxrss_after_bytes": usageAfter.Maxrss * rssScale}
	raw, _ := json.Marshal(measurement)
	t.Log(string(raw))
	runtime.KeepAlive(result)
}
