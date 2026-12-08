package brokers

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
)

// Source librdkafka's fetcher refreshes metadata on NotLeaderOrFollower;
// OffsetOutOfRange resets to configured default largest (no Otto override).
// These peers expose actual encoded API failures, not synthetic retry callbacks.
func TestKafkaRetentionOffsetOutOfRangeResetsToSourceDefaultLatest(t *testing.T) {
	var peer *kafkaProtocolPeer
	var latest atomic.Int32
	var mu sync.Mutex
	var offsets []int64
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				target := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(0)
					if p.Timestamp == -1 {
						offset = 2
						if latest.Add(1) > 1 {
							offset = 5
						}
					}
					target.Partitions = append(target.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, target)
			}
			return out, nil
		case *kmsg.FetchRequest:
			requested := r.Topics[0].Partitions[0].FetchOffset
			mu.Lock()
			offsets = append(offsets, requested)
			mu.Unlock()
			part := kmsg.FetchResponseTopicPartition{Partition: 0, HighWatermark: 6, LastStableOffset: 6, LogStartOffset: 3}
			if requested < 3 {
				part.ErrorCode = 1
			} else if requested == 5 {
				part.RecordBatches = kafkaFixtureBatch(5, 5, []kmsg.Record{{Value: []byte("after-retention")}})
			} else {
				return nil, fmt.Errorf("reset chose non-source offset %d", requested)
			}
			out := kmsg.NewPtrFetchResponse()
			out.Topics = []kmsg.FetchResponseTopic{{Topic: "fixture", TopicID: kafkaFixtureTopicID, Partitions: []kmsg.FetchResponseTopicPartition{part}}}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected retention API %d", req.Key())
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	wait := uint64(1700)
	result, e := c.ConsumeRaw(context.Background(), "fixture", ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 2, MaxWaitMS: &wait})
	mu.Lock()
	got := append([]int64(nil), offsets...)
	mu.Unlock()
	if e != nil || len(result.Messages) != 1 || result.Messages[0].Offset != 5 || string(result.Messages[0].Value) != "after-retention" || result.Incomplete || len(got) < 2 || got[0] != 0 || got[1] != 5 {
		t.Fatal("retention did not reset to source largest", result, e, got)
	}
	if len(result.Partitions) != 1 || result.Partitions[0].Low != 0 || result.Partitions[0].High != 2 {
		t.Fatal("changed source initial watermark snapshot", result.Partitions)
	}
}
func TestKafkaLeaderErrorRefreshesActualMetadataAndRoutesNewLeader(t *testing.T) {
	var first, second *kafkaProtocolPeer
	var changed atomic.Bool
	var oldFetch, newFetch atomic.Int32
	metadata := func() *kmsg.MetadataResponse {
		out := first.metadata()
		p1 := first.listener.Addr().(*net.TCPAddr).Port
		p2 := second.listener.Addr().(*net.TCPAddr).Port
		out.Brokers = []kmsg.MetadataResponseBroker{{NodeID: 1, Host: "127.0.0.1", Port: int32(p1)}, {NodeID: 2, Host: "127.0.0.1", Port: int32(p2)}}
		out.Topics[0].Partitions[0].Replicas = []int32{1, 2}
		out.Topics[0].Partitions[0].ISR = []int32{1, 2}
		out.Topics[0].Partitions[0].LeaderEpoch = 1
		if changed.Load() {
			out.Topics[0].Partitions[0].Leader = 2
			out.Topics[0].Partitions[0].LeaderEpoch = 2
		}
		return out
	}
	handler := func(isFirst bool) func(kmsg.Request) (kmsg.Response, error) {
		return func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return metadata(), nil
			case *kmsg.ListOffsetsRequest:
				out := kmsg.NewPtrListOffsetsResponse()
				for _, t := range r.Topics {
					target := kmsg.ListOffsetsResponseTopic{Topic: t.Topic}
					for _, p := range t.Partitions {
						o := int64(0)
						if p.Timestamp == -1 {
							o = 1
						}
						target.Partitions = append(target.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: o})
					}
					out.Topics = append(out.Topics, target)
				}
				return out, nil
			case *kmsg.FetchRequest:
				part := kmsg.FetchResponseTopicPartition{Partition: 0, HighWatermark: 1, LastStableOffset: 1}
				if isFirst {
					oldFetch.Add(1)
					changed.Store(true)
					part.ErrorCode = 6
				} else {
					newFetch.Add(1)
					if r.Topics[0].Partitions[0].CurrentLeaderEpoch != 2 {
						return nil, fmt.Errorf("new leader epoch not refreshed")
					}
					part.RecordBatches = kafkaFixtureBatch(0, 0, []kmsg.Record{{Value: []byte("new-leader")}})
				}
				out := kmsg.NewPtrFetchResponse()
				out.Topics = []kmsg.FetchResponseTopic{{Topic: "fixture", TopicID: kafkaFixtureTopicID, Partitions: []kmsg.FetchResponseTopicPartition{part}}}
				return out, nil
			}
			return nil, fmt.Errorf("unexpected leader API %d", req.Key())
		}
	}
	first = newKafkaProtocolPeer(t, handler(true))
	second = newKafkaProtocolPeer(t, handler(false))
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: first.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	wait := uint64(1700)
	result, e := c.ConsumeRaw(ctx, "fixture", ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 1, MaxWaitMS: &wait})
	if e != nil || len(result.Messages) != 1 || string(result.Messages[0].Value) != "new-leader" || result.Incomplete || oldFetch.Load() != 1 || newFetch.Load() != 1 {
		t.Fatal("leader metadata was not refreshed", result, e, oldFetch.Load(), newFetch.Load())
	}
}

func TestKafkaRecoveryMetadataCannotOutliveConsumeDeadlineOrClientClose(t *testing.T) {
	var peer *kafkaProtocolPeer
	var errored atomic.Bool
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			if errored.Load() {
				select {
				case entered <- struct{}{}:
				default:
				}
				<-release
			}
			return peer.metadata(), nil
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
			errored.Store(true)
			out := kmsg.NewPtrFetchResponse()
			out.Topics = []kmsg.FetchResponseTopic{{Topic: "fixture", TopicID: kafkaFixtureTopicID, Partitions: []kmsg.FetchResponseTopicPartition{{Partition: 0, ErrorCode: 6}}}}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected bounded recovery API %d", req.Key())
	})
	// The private server callback owns its block independently of the client;
	// release it before the peer cleanup, even if an assertion fails.
	t.Cleanup(unblock)
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	wait := uint64(120)
	started := time.Now()
	result, e := c.ConsumeRaw(context.Background(), "fixture", ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 1, MaxWaitMS: &wait})
	if e != nil || !result.Incomplete || len(result.Messages) != 0 || time.Since(started) > time.Second {
		t.Fatal("metadata control escaped peek deadline", result, e, time.Since(started))
	}
	select {
	case <-entered:
	default:
		t.Fatal("fixture never entered actual recovery metadata")
	}
	closed := make(chan struct{})
	go func() { c.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("client Close retained blocked recovery request")
	}
	unblock()
}
