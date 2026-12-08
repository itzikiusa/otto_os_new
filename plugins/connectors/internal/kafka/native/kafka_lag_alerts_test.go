package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestKafkaLagAlertsSweep(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			testKafkaLagAlertsSweep(t, legacy)
		})
	}
}

func testKafkaLagAlertsSweep(t *testing.T, legacy bool) {
	t.Helper()
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			response := peer.metadata()
			response.Topics[0].Partitions = append(response.Topics[0].Partitions,
				kmsg.MetadataResponseTopicPartition{Partition: 1, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}})
			missing := "missing-watermark"
			response.Topics = append(response.Topics, kmsg.MetadataResponseTopic{
				Topic: &missing,
				Partitions: []kmsg.MetadataResponseTopicPartition{
					{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}},
				},
			})
			return response, nil
		case *kmsg.FindCoordinatorRequest:
			broker := peer.metadata().Brokers[0]
			response := kmsg.NewPtrFindCoordinatorResponse()
			response.NodeID, response.Host, response.Port = broker.NodeID, broker.Host, broker.Port
			return response, nil
		case *kmsg.OffsetFetchRequest:
			response := kmsg.NewPtrOffsetFetchResponse()
			if legacy && len(r.Topics) == 0 {
				return response, nil
			}
			switch r.Group {
			case "a":
				response.Topics = lagAlertTestCommits(7)
			case "b":
				response.Topics = lagAlertTestCommits(9)
			case "c-denied":
				response.ErrorCode = 30
			}
			return response, nil
		case *kmsg.ListOffsetsRequest:
			response := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, partition := range topic.Partitions {
					var offset int64
					if partition.Timestamp == -1 {
						offset = 12
						if topic.Topic == "missing-watermark" {
							offset = -1
						}
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{
						Partition: partition.Partition, Offset: offset,
					})
				}
				response.Topics = append(response.Topics, row)
			}
			return response, nil
		default:
			return nil, fmt.Errorf("unexpected lag alert API %d", req.Key())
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

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	groups := []string{"a", "b"}
	if !legacy {
		groups = append(groups, "c-denied", "z-skipped")
	}
	got, err := client.EvaluateLagAlerts(ctx, groups)
	want := map[string]int64{"a:fixture": 5, "b:fixture": 3}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("lag projection = %v, %v, want %v", got, err, want)
	}

	peer.mu.Lock()
	defer peer.mu.Unlock()
	var probed []string
	explicitFallbacks := 0
	batched := map[int64]int{}
	metadataAll := 0
	for _, req := range peer.requests {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			if r.Topics == nil {
				metadataAll++
			}
		case *kmsg.OffsetFetchRequest:
			if len(r.Topics) == 0 {
				probed = append(probed, r.Group)
			} else if legacy {
				explicitFallbacks++
			}
		case *kmsg.ListOffsetsRequest:
			if len(r.Topics) == 2 && len(r.Topics[0].Partitions)+len(r.Topics[1].Partitions) == 3 {
				batched[r.Topics[0].Partitions[0].Timestamp]++
			}
		}
	}
	wantProbed := []string{"a", "b", "c-denied"}
	wantFallbacks, wantMetadataAll := 0, 0
	if legacy {
		wantProbed = []string{"a", "b"}
		wantFallbacks, wantMetadataAll = 2, 1
	}
	if !reflect.DeepEqual(probed, wantProbed) || explicitFallbacks != wantFallbacks ||
		metadataAll != wantMetadataAll || batched[-2] != 1 || batched[-1] != 1 {
		t.Fatalf("broker traffic: probes=%v explicit=%d metadataAll=%d batched=%v", probed, explicitFallbacks, metadataAll, batched)
	}
}

func lagAlertTestCommits(offset int64) []kmsg.OffsetFetchResponseTopic {
	return []kmsg.OffsetFetchResponseTopic{
		{Topic: "fixture", Partitions: []kmsg.OffsetFetchResponseTopicPartition{
			{Partition: 0, Offset: offset}, {Partition: 1, Offset: 99},
		}},
		{Topic: "missing-watermark", Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 1}}},
		{Topic: "_schemas", Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 2}}},
	}
}

func TestKafkaLagAlertsRefuseOversizedGroupSetBeforeBrokerContact(t *testing.T) {
	peer := newKafkaProtocolPeer(t, nil)
	client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if got, err := client.EvaluateLagAlerts(context.Background(), nil); err != nil || len(got) != 0 {
		t.Fatalf("empty group evaluation = %v, %v", got, err)
	}
	if got, err := client.EvaluateLagAlerts(context.Background(), make([]string, 21)); err == nil || got != nil {
		t.Fatalf("oversized group evaluation = %v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := client.EvaluateLagAlerts(ctx, []string{"cancelled"}); !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("cancelled group evaluation = %v, %v", got, err)
	}
	if connections := peer.accepted.Load(); connections != 0 {
		t.Fatalf("opened %d Kafka connections without admitted groups", connections)
	}
}

// startCappedKafkaProxy mirrors broker-wire.py's Proxy(max_workers=12) ceiling:
// 1 accept thread + 11 bridge slots. Connection #12 is accepted by the listener
// and parked until an active bridge closes.
func startCappedKafkaProxy(t *testing.T, backend string, maxBridges int) (string, int32, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var accepted atomic.Int64
	sem := make(chan struct{}, maxBridges)
	done := make(chan struct{})
	var mu sync.Mutex
	closing := false
	conns := map[net.Conn]struct{}{}
	track := func(c net.Conn) bool {
		mu.Lock()
		defer mu.Unlock()
		if closing {
			return false
		}
		conns[c] = struct{}{}
		return true
	}
	untrack := func(c net.Conn) {
		mu.Lock()
		delete(conns, c)
		mu.Unlock()
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			clientConn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			if !track(clientConn) {
				clientConn.Close()
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer func() {
					c.Close()
					untrack(c)
				}()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-done:
					return
				}
				backendConn, err := net.DialTimeout("tcp4", backend, 2*time.Second)
				if err != nil {
					return
				}
				if !track(backendConn) {
					backendConn.Close()
					return
				}
				defer func() {
					backendConn.Close()
					untrack(backendConn)
				}()
				copyDone := make(chan struct{})
				go func() {
					defer close(copyDone)
					_, _ = io.Copy(backendConn, c)
					if tcp, ok := backendConn.(*net.TCPConn); ok {
						_ = tcp.CloseWrite()
					}
				}()
				_, _ = io.Copy(c, backendConn)
				if tcp, ok := c.(*net.TCPConn); ok {
					_ = tcp.CloseWrite()
				}
				<-copyDone
			}(clientConn)
		}
	}()
	t.Cleanup(func() {
		close(done)
		ln.Close()
		mu.Lock()
		closing = true
		for c := range conns {
			c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	addr := ln.Addr().(*net.TCPAddr)
	return addr.String(), int32(addr.Port), &accepted
}

func TestKafkaLagAlertsReusesConsumerWithinElevenConnectionProxyCap(t *testing.T) {
	var proxyPort atomic.Int32
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			response := peer.metadata()
			response.Brokers[0].Port = proxyPort.Load()
			response.Topics[0].Partitions = append(response.Topics[0].Partitions,
				kmsg.MetadataResponseTopicPartition{Partition: 1, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}})
			return response, nil
		case *kmsg.ProduceRequest:
			return kafkaPeerProduceResponse(r), nil
		case *kmsg.FindCoordinatorRequest:
			response := kmsg.NewPtrFindCoordinatorResponse()
			response.NodeID, response.Host, response.Port = 1, "127.0.0.1", proxyPort.Load()
			return response, nil
		case *kmsg.OffsetCommitRequest:
			response := kmsg.NewPtrOffsetCommitResponse()
			for _, topic := range r.Topics {
				row := kmsg.OffsetCommitResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					row.Partitions = append(row.Partitions, kmsg.OffsetCommitResponseTopicPartition{Partition: p.Partition})
				}
				response.Topics = append(response.Topics, row)
			}
			return response, nil
		case *kmsg.OffsetFetchRequest:
			response := kmsg.NewPtrOffsetFetchResponse()
			switch r.Group {
			case "lag-fixture-a":
				response.Topics = []kmsg.OffsetFetchResponseTopic{{
					Topic: "fixture",
					Partitions: []kmsg.OffsetFetchResponseTopicPartition{
						{Partition: 0, Offset: 0}, {Partition: 1, Offset: 2},
					},
				}}
			case "lag-fixture-b":
				response.Topics = []kmsg.OffsetFetchResponseTopic{{
					Topic: "fixture",
					Partitions: []kmsg.OffsetFetchResponseTopicPartition{
						{Partition: 0, Offset: 2}, {Partition: 1, Offset: 2},
					},
				}}
			case "lag-fixture-absent":
				// Absent group returns empty topics with no error, matching Redpanda.
			}
			return response, nil
		case *kmsg.ListOffsetsRequest:
			response := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					var offset int64
					if p.Timestamp == -1 {
						if p.Partition == 0 {
							offset = 4
						} else {
							offset = 2
						}
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{
						Partition: p.Partition, Offset: offset,
					})
				}
				response.Topics = append(response.Topics, row)
			}
			return response, nil
		default:
			return nil, fmt.Errorf("unexpected API %d", req.Key())
		}
	})
	var proxyAddr string
	var port int32
	var proxyAccepted *atomic.Int64
	proxyAddr, port, proxyAccepted = startCappedKafkaProxy(t, peer.Address(), 11)
	proxyPort.Store(port)

	client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: proxyAddr}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Reproduce pure-worker-broker.py: produce (c.producer) + commit (c.adminWriter)
	// before evaluating 2 committed groups + 1 absent group.
	part0 := int32(0)
	if _, err := client.Produce(ctx, "fixture", ProduceReq{Partition: &part0, Value: "lag-fixture-0-0"}); err != nil {
		t.Fatalf("produce: %v", err)
	}
	for _, group := range []string{"lag-fixture-a", "lag-fixture-b"} {
		if failure := client.ResetOffsets(ctx, group, map[TopicPartition]int64{
			{Topic: "fixture", Partition: 0}: 0, {Topic: "fixture", Partition: 1}: 2,
		}); failure != nil {
			t.Fatalf("commit %s: %v", group, failure.IntoError())
		}
	}

	got, err := client.EvaluateLagAlerts(ctx, []string{"lag-fixture-a", "lag-fixture-b", "lag-fixture-absent"})
	want := map[string]int64{"lag-fixture-a:fixture": 4, "lag-fixture-b:fixture": 2}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("lag projection = %v, %v, want %v (accepted=%d)", got, err, want, proxyAccepted.Load())
	}
	if len(client.groups) != 0 {
		t.Fatalf("unexpected per-group clients retained: %d", len(client.groups))
	}
	if opened := proxyAccepted.Load(); opened > 6 {
		t.Fatalf("opened %d proxy connections across produce+commit+3 groups, want <= 6", opened)
	}

	// Verify O(1) connection scaling across the full 20-group alert cap.
	twenty := make([]string, kafkaLagAlertMaxGroups)
	for i := range twenty {
		twenty[i] = fmt.Sprintf("lag-fixture-many-%02d", i)
	}
	before := proxyAccepted.Load()
	if _, err := client.EvaluateLagAlerts(ctx, twenty); err != nil {
		t.Fatalf("20-group sweep: %v", err)
	}
	if delta := proxyAccepted.Load() - before; delta != 0 {
		t.Fatalf("20-group sweep opened %d additional connections on warm consumer, want 0", delta)
	}
}
