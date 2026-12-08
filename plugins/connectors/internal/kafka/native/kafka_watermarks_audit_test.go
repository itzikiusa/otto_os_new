package native

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestKafkaBatchWatermarksAuditProfileRotationIsolation(t *testing.T) {
	inFlightA := make(chan struct{})
	var signalA sync.Once
	releaseA := make(chan struct{})

	newPeer := func(high int64, park bool) *kafkaProtocolPeer {
		var p *kafkaProtocolPeer
		p = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return p.metadata(), nil
			case *kmsg.ListOffsetsRequest:
				if park {
					signalA.Do(func() { close(inFlightA) })
					<-releaseA
				}
				resp := kmsg.NewPtrListOffsetsResponse()
				for _, topic := range r.Topics {
					row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
					for _, part := range topic.Partitions {
						offset := int64(0)
						if part.Timestamp == -1 {
							offset = high
						}
						row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{
							Partition: part.Partition, Offset: offset,
						})
					}
					resp.Topics = append(resp.Topics, row)
				}
				return resp, nil
			default:
				return nil, fmt.Errorf("unexpected rotation audit API %d", req.Key())
			}
		})
		return p
	}

	peerA := newPeer(4, true)
	t.Cleanup(func() {
		select {
		case <-releaseA:
		default:
			close(releaseA)
		}
	})
	peerB := newPeer(9, false)

	clientA, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peerA.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer clientA.Close()

	target := []TopicPartition{{Topic: "fixture", Partition: 0}}
	resA := make(chan map[TopicPartition]KafkaWatermark, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		resA <- clientA.BatchWatermarks(ctx, target)
	}()

	select {
	case <-inFlightA:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight BatchWatermarks did not reach Broker A")
	}

	// Simulate saved-profile rotation while Broker A's BatchWatermarks is parked:
	// replacement client must read exclusively from Broker B.
	clientB, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peerB.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer clientB.Close()

	ctxB, cancelB := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelB()
	wmB := clientB.BatchWatermarks(ctxB, target)
	if wmB[target[0]] != (KafkaWatermark{Low: 0, High: 9}) {
		t.Fatalf("Broker B watermarks = %v, want {0 9}", wmB)
	}
	if peerB.count(2) != 2 {
		t.Fatalf("Broker B ListOffsets calls = %d, want 2", peerB.count(2))
	}

	close(releaseA)
	select {
	case wmA := <-resA:
		if wmA[target[0]] != (KafkaWatermark{Low: 0, High: 4}) {
			t.Fatalf("Broker A in-flight watermarks = %v, want {0 4}", wmA)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Broker A in-flight BatchWatermarks did not finish after release")
	}
}

func TestKafkaBatchWatermarksAuditStalePoolRecoveryAndPartialFallback(t *testing.T) {
	t.Run("stale_socket_recovery", func(t *testing.T) {
		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return peer.metadata(), nil
			case *kmsg.ListOffsetsRequest:
				resp := kmsg.NewPtrListOffsetsResponse()
				for _, topic := range r.Topics {
					row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
					for _, part := range topic.Partitions {
						offset := int64(0)
						if part.Timestamp == -1 {
							offset = 10
						}
						row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{
							Partition: part.Partition, Offset: offset,
						})
					}
					resp.Topics = append(resp.Topics, row)
				}
				return resp, nil
			default:
				return nil, fmt.Errorf("unexpected stale-socket API %d", req.Key())
			}
		})

		client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		target := []TopicPartition{{Topic: "fixture", Partition: 0}}
		if wm := client.BatchWatermarks(ctx, target); wm[target[0]] != (KafkaWatermark{Low: 0, High: 10}) {
			t.Fatalf("warm BatchWatermarks = %v", wm)
		}
		before := peer.accepted.Load()

		// Sever all server-side sockets to simulate a stale idle pool entry.
		peer.mu.Lock()
		for conn := range peer.connections {
			_ = conn.Close()
		}
		peer.mu.Unlock()

		if wm := client.BatchWatermarks(ctx, target); wm[target[0]] != (KafkaWatermark{Low: 0, High: 10}) {
			t.Fatalf("post-disconnect BatchWatermarks = %v, want {0 10}", wm)
		}
		if peer.accepted.Load() <= before {
			t.Fatalf("expected reconnect after stale socket close (accepted=%d, before=%d)", peer.accepted.Load(), before)
		}
	})

	t.Run("stale_partition_partial_fallback_never_fabricates_zero", func(t *testing.T) {
		var fallbackP0, fallbackP1 atomic.Int32
		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				md := peer.metadata()
				md.Topics[0].Partitions = append(md.Topics[0].Partitions,
					kmsg.MetadataResponseTopicPartition{Partition: 1, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}})
				return md, nil
			case *kmsg.ListOffsetsRequest:
				resp := kmsg.NewPtrListOffsetsResponse()
				for _, topic := range r.Topics {
					row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
					single := len(topic.Partitions) == 1
					for _, part := range topic.Partitions {
						if single {
							if part.Partition == 0 {
								fallbackP0.Add(1)
							} else if part.Partition == 1 {
								fallbackP1.Add(1)
							}
						}
						if part.Partition == 1 {
							row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{
								Partition: 1, ErrorCode: 3, Offset: -1,
							})
							continue
						}
						offset := int64(0)
						if part.Timestamp == -1 {
							offset = 10
						}
						row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{
							Partition: 0, Offset: offset,
						})
					}
					resp.Topics = append(resp.Topics, row)
				}
				return resp, nil
			default:
				return nil, fmt.Errorf("unexpected partial-fallback API %d", req.Key())
			}
		})

		client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		p0 := TopicPartition{Topic: "fixture", Partition: 0}
		p1 := TopicPartition{Topic: "fixture", Partition: 1}
		wm := client.BatchWatermarks(ctx, []TopicPartition{p0, p1})
		if wm[p0] != (KafkaWatermark{Low: 0, High: 10}) {
			t.Fatalf("resolved partition 0 watermark = %v, want {0 10}", wm)
		}
		if _, exists := wm[p1]; exists {
			t.Fatalf("unresolved partition 1 must be omitted, got %v", wm[p1])
		}
		if fallbackP0.Load() != 0 || fallbackP1.Load() == 0 {
			t.Fatalf("fallback targets p0=%d p1=%d, want p0=0 and p1>0", fallbackP0.Load(), fallbackP1.Load())
		}

		// TopicsMessageCounts must report -1 (unavailable), never 0, when any
		// cached partition lacks a watermark.
		counts, err := client.TopicsMessageCounts(ctx, []string{"fixture"})
		if err != nil || counts["fixture"] != -1 {
			t.Fatalf("TopicsMessageCounts with missing partition watermark = %v, %v, want -1", counts, err)
		}
	})
}

func TestKafkaBatchWatermarksAuditAbsentGroupZeroWatermarksAndBoundedFallback(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("all_absent_legacy=%t", legacy), func(t *testing.T) {
			var peer *kafkaProtocolPeer
			peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
				switch req.(type) {
				case *kmsg.MetadataRequest:
					return peer.metadata(), nil
				case *kmsg.FindCoordinatorRequest:
					broker := peer.metadata().Brokers[0]
					resp := kmsg.NewPtrFindCoordinatorResponse()
					resp.NodeID, resp.Host, resp.Port = broker.NodeID, broker.Host, broker.Port
					return resp, nil
				case *kmsg.OffsetFetchRequest:
					return kmsg.NewPtrOffsetFetchResponse(), nil
				default:
					return nil, fmt.Errorf("unexpected absent-group API %d", req.Key())
				}
			})
			if legacy {
				peer.mu.Lock()
				peer.apiMax = map[int16]int16{9: 1}
				peer.mu.Unlock()
			}
			client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			got, err := client.EvaluateLagAlerts(ctx, []string{"lag-fixture-absent-1", "lag-fixture-absent-2"})
			if err != nil || len(got) != 0 {
				t.Fatalf("all-absent EvaluateLagAlerts = %v, %v, want empty map", got, err)
			}
			if peer.count(2) != 0 {
				t.Fatalf("all-absent sweep issued %d ListOffsets calls, want 0", peer.count(2))
			}
			if opened := peer.accepted.Load(); opened > 2 {
				t.Fatalf("all-absent sweep opened %d connections, want <= 2", opened)
			}
		})
	}

	t.Run("mixed_absent_and_committed_union_only", func(t *testing.T) {
		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return peer.metadata(), nil
			case *kmsg.FindCoordinatorRequest:
				broker := peer.metadata().Brokers[0]
				resp := kmsg.NewPtrFindCoordinatorResponse()
				resp.NodeID, resp.Host, resp.Port = broker.NodeID, broker.Host, broker.Port
				return resp, nil
			case *kmsg.OffsetFetchRequest:
				resp := kmsg.NewPtrOffsetFetchResponse()
				if r.Group == "lag-fixture-a" {
					resp.Topics = []kmsg.OffsetFetchResponseTopic{{
						Topic:      "fixture",
						Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 3}},
					}}
				}
				return resp, nil
			case *kmsg.ListOffsetsRequest:
				resp := kmsg.NewPtrListOffsetsResponse()
				for _, topic := range r.Topics {
					row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
					for _, part := range topic.Partitions {
						offset := int64(0)
						if part.Timestamp == -1 {
							offset = 7
						}
						row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{
							Partition: part.Partition, Offset: offset,
						})
					}
					resp.Topics = append(resp.Topics, row)
				}
				return resp, nil
			default:
				return nil, fmt.Errorf("unexpected mixed-absent API %d", req.Key())
			}
		})

		client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		got, err := client.EvaluateLagAlerts(ctx, []string{"lag-fixture-a", "lag-fixture-absent"})
		want := map[string]int64{"lag-fixture-a:fixture": 4}
		if err != nil || !maps.Equal(got, want) {
			t.Fatalf("mixed EvaluateLagAlerts = %v, %v, want %v", got, err, want)
		}
		if peer.count(9) != 2 || peer.count(2) != 2 || peer.accepted.Load() > 2 {
			t.Fatalf("unexpected mixed traffic: offsetFetch=%d listOffsets=%d conns=%d",
				peer.count(9), peer.count(2), peer.accepted.Load())
		}
	})

	t.Run("bounded_parent_deadline_stops_stalled_watermarks", func(t *testing.T) {
		release := make(chan struct{})
		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return peer.metadata(), nil
			case *kmsg.FindCoordinatorRequest:
				broker := peer.metadata().Brokers[0]
				resp := kmsg.NewPtrFindCoordinatorResponse()
				resp.NodeID, resp.Host, resp.Port = broker.NodeID, broker.Host, broker.Port
				return resp, nil
			case *kmsg.OffsetFetchRequest:
				resp := kmsg.NewPtrOffsetFetchResponse()
				if r.Group == "lag-fixture-a" {
					resp.Topics = []kmsg.OffsetFetchResponseTopic{{
						Topic:      "fixture",
						Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 1}},
					}}
				}
				return resp, nil
			case *kmsg.ListOffsetsRequest:
				<-release
				return kmsg.NewPtrListOffsetsResponse(), nil
			default:
				return nil, fmt.Errorf("unexpected deadline audit API %d", req.Key())
			}
		})
		t.Cleanup(func() { close(release) })

		client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		started := time.Now()
		_, err = client.EvaluateLagAlerts(ctx, []string{"lag-fixture-a", "lag-fixture-absent"})
		elapsed := time.Since(started)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("stalled watermarks err = %v, want context.DeadlineExceeded", err)
		}
		if elapsed > time.Second {
			t.Fatalf("stalled watermarks exceeded tight parent deadline: %v", elapsed)
		}
	})
}
