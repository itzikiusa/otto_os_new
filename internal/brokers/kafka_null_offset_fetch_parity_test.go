package brokers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/core"
)

func TestKafkaNullFirstOffsetFetchRustParityV8AndV5(t *testing.T) {
	for _, tc := range []struct {
		name    string
		apiMax9 int16
		wantV8  bool
	}{
		{"modern_v8_plus", 10, true},
		{"compat_0_10_2_to_v5", 5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var allMetaHits, nullFetchHits atomic.Int32
			var peer *kafkaProtocolPeer
			peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
				switch r := req.(type) {
				case *kmsg.MetadataRequest:
					md := peer.metadata()
					if r.Topics == nil {
						allMetaHits.Add(1)
					}
					md.Topics = []kmsg.MetadataResponseTopic{{
						Topic:      kmsg.StringPtr("orders"),
						Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}},
					}}
					return md, nil
				case *kmsg.FindCoordinatorRequest:
					broker := peer.metadata().Brokers[0]
					resp := kmsg.NewPtrFindCoordinatorResponse()
					resp.NodeID = 1
					resp.Host = broker.Host
					resp.Port = broker.Port
					resp.Coordinators = []kmsg.FindCoordinatorResponseCoordinator{{Key: r.CoordinatorKey, NodeID: 1, Host: broker.Host, Port: broker.Port}}
					return resp, nil
				case *kmsg.DescribeGroupsRequest:
					resp := kmsg.NewPtrDescribeGroupsResponse()
					for _, g := range r.Groups {
						resp.Groups = append(resp.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
					}
					return resp, nil
				case *kmsg.OffsetFetchRequest:
					resp := kmsg.NewPtrOffsetFetchResponse()
					if tc.wantV8 {
						if r.Version < 8 || len(r.Groups) != 1 || r.Groups[0].Group != "g1" || r.Groups[0].Topics != nil {
							return nil, fmt.Errorf("expected v8+ NULL-topics OffsetFetch, got v%d groups=%+v", r.Version, r.Groups)
						}
						nullFetchHits.Add(1)
						resp.Groups = []kmsg.OffsetFetchResponseGroup{{
							Group: "g1",
							Topics: []kmsg.OffsetFetchResponseGroupTopic{
								{Topic: "orders", Partitions: []kmsg.OffsetFetchResponseGroupTopicPartition{
									{Partition: 0, Offset: 3},
									{Partition: 1, Offset: -1},
									{Partition: 2, Offset: 5, ErrorCode: 3},
								}},
								{Topic: "__consumer_offsets", Partitions: []kmsg.OffsetFetchResponseGroupTopicPartition{{Partition: 0, Offset: 1}}},
							},
						}}
					} else {
						if r.Version < 2 || r.Version >= 8 || r.Group != "g1" || r.Topics != nil {
							return nil, fmt.Errorf("expected v2..v7 NULL-topics OffsetFetch, got v%d topics=%+v", r.Version, r.Topics)
						}
						nullFetchHits.Add(1)
						resp.Topics = []kmsg.OffsetFetchResponseTopic{
							{Topic: "orders", Partitions: []kmsg.OffsetFetchResponseTopicPartition{
								{Partition: 0, Offset: 3},
								{Partition: 1, Offset: -1},
								{Partition: 2, Offset: 5, ErrorCode: 3},
							}},
							{Topic: "__consumer_offsets", Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 1}}},
						}
					}
					return resp, nil
				case *kmsg.ListOffsetsRequest:
					resp := kmsg.NewPtrListOffsetsResponse()
					for _, topic := range r.Topics {
						rt := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
						for _, p := range topic.Partitions {
							off := int64(10)
							if p.Timestamp == -2 {
								off = 0
							}
							rt.Partitions = append(rt.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: off})
						}
						resp.Topics = append(resp.Topics, rt)
					}
					return resp, nil
				default:
					return nil, fmt.Errorf("unexpected API %d", req.Key())
				}
			})
			peer.mu.Lock()
			peer.apiMax = map[int16]int16{9: tc.apiMax9}
			peer.mu.Unlock()

			c, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Close)

			detail, err := c.DescribeGroup(context.Background(), "g1")
			if err != nil {
				t.Fatalf("DescribeGroup(%s): %v", tc.name, err)
			}
			if detail.TotalLag != 7 || len(detail.Offsets) != 1 || detail.Offsets[0].Topic != "orders" || detail.Offsets[0].Partition != 0 {
				t.Fatalf("unexpected detail (must filter internal, negative, and errored partitions): %+v", detail)
			}
			if nullFetchHits.Load() != 1 || allMetaHits.Load() != 0 {
				t.Fatalf("expected 1 NULL-topics OffsetFetch and 0 all-topics Metadata RPCs, got null=%d meta=%d", nullFetchHits.Load(), allMetaHits.Load())
			}
		})
	}
}

func TestKafkaNullFirstLegacyFallbackAndACL29_30_31(t *testing.T) {
	// 1. Unsupported legacy broker (OffsetFetch v1 / 0.10.0) falls back to explicit metadata + partitions.
	t.Run("legacy_v1_broker_fallback", func(t *testing.T) {
		var explicitHits, allMetaHits atomic.Int32
		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				md := peer.metadata()
				md.Topics = []kmsg.MetadataResponseTopic{{
					Topic:      kmsg.StringPtr("orders"),
					Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}},
				}}
				if r.Topics == nil {
					allMetaHits.Add(1)
				}
				return md, nil
			case *kmsg.FindCoordinatorRequest:
				broker := peer.metadata().Brokers[0]
				resp := kmsg.NewPtrFindCoordinatorResponse()
				resp.NodeID = 1
				resp.Host = broker.Host
				resp.Port = broker.Port
				return resp, nil
			case *kmsg.DescribeGroupsRequest:
				resp := kmsg.NewPtrDescribeGroupsResponse()
				for _, g := range r.Groups {
					resp.Groups = append(resp.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
				}
				return resp, nil
			case *kmsg.OffsetFetchRequest:
				resp := kmsg.NewPtrOffsetFetchResponse()
				if len(r.Topics) > 0 {
					explicitHits.Add(1)
					resp.Topics = []kmsg.OffsetFetchResponseTopic{{
						Topic:      "orders",
						Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 4}},
					}}
				}
				return resp, nil
			case *kmsg.ListOffsetsRequest:
				resp := kmsg.NewPtrListOffsetsResponse()
				for _, topic := range r.Topics {
					rt := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
					for _, p := range topic.Partitions {
						off := int64(10)
						if p.Timestamp == -2 {
							off = 0
						}
						rt.Partitions = append(rt.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: off})
					}
					resp.Topics = append(resp.Topics, rt)
				}
				return resp, nil
			default:
				return nil, fmt.Errorf("unexpected legacy v1 API %d", req.Key())
			}
		})
		peer.mu.Lock()
		peer.apiMax = map[int16]int16{9: 1}
		peer.mu.Unlock()

		c, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)

		detail, err := c.DescribeGroup(context.Background(), "legacy-v1")
		if err != nil || detail.TotalLag != 6 {
			t.Fatalf("legacy v1 fallback DescribeGroup: %+v err=%v", detail, err)
		}
		if explicitHits.Load() != 1 || allMetaHits.Load() != 1 {
			t.Fatalf("expected 1 explicit fallback + 1 metadata fetch, got explicit=%d meta=%d", explicitHits.Load(), allMetaHits.Load())
		}
	})

	// 2. All 3 Rust ACL codes (29 Topic, 30 Group, 31 Cluster) MUST fail closed with core.Forbidden
	//    and NEVER trigger explicit fallback or all-topics Metadata!
	for _, code := range []int16{29, 30, 31} {
		code := code
		t.Run(fmt.Sprintf("acl_code_%d_no_fallback", code), func(t *testing.T) {
			var fallbackHits, allMetaHits atomic.Int32
			var peer *kafkaProtocolPeer
			peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
				switch r := req.(type) {
				case *kmsg.MetadataRequest:
					if r.Topics == nil {
						allMetaHits.Add(1)
					}
					return peer.metadata(), nil
				case *kmsg.FindCoordinatorRequest:
					broker := peer.metadata().Brokers[0]
					resp := kmsg.NewPtrFindCoordinatorResponse()
					resp.NodeID = 1
					resp.Host = broker.Host
					resp.Port = broker.Port
					resp.Coordinators = []kmsg.FindCoordinatorResponseCoordinator{{Key: r.CoordinatorKey, NodeID: 1, Host: broker.Host, Port: broker.Port}}
					return resp, nil
				case *kmsg.DescribeGroupsRequest:
					resp := kmsg.NewPtrDescribeGroupsResponse()
					for _, g := range r.Groups {
						resp.Groups = append(resp.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
					}
					return resp, nil
				case *kmsg.OffsetFetchRequest:
					if r.Version >= 8 && len(r.Groups) == 1 && r.Groups[0].Topics != nil {
						fallbackHits.Add(1)
					}
					resp := kmsg.NewPtrOffsetFetchResponse()
					resp.Groups = []kmsg.OffsetFetchResponseGroup{{Group: "acl-g", ErrorCode: code}}
					return resp, nil
				default:
					return nil, fmt.Errorf("unexpected ACL API %d", req.Key())
				}
			})
			peer.mu.Lock()
			peer.apiMax = map[int16]int16{9: 10}
			peer.mu.Unlock()

			c, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Close)

			_, err = c.DescribeGroup(context.Background(), "acl-g")
			var ce core.Error
			if !errors.As(err, &ce) || ce.Kind != core.Forbidden {
				t.Fatalf("ACL code %d: expected core.Forbidden, got %v", code, err)
			}
			if fallbackHits.Load() != 0 || allMetaHits.Load() != 0 {
				t.Fatalf("ACL code %d triggered fallback/metadata: fallback=%d meta=%d", code, fallbackHits.Load(), allMetaHits.Load())
			}
		})
	}

	// 3. External topic append by another client observed immediately despite warm Overview metadata cache.
	t.Run("external_topic_append_immediate", func(t *testing.T) {
		var mu sync.Mutex
		appended := false
		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				md := peer.metadata()
				md.Topics = []kmsg.MetadataResponseTopic{{
					Topic:      kmsg.StringPtr("orders"),
					Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}},
				}}
				mu.Lock()
				ext := appended
				mu.Unlock()
				if ext {
					md.Topics = append(md.Topics, kmsg.MetadataResponseTopic{
						Topic:      kmsg.StringPtr("ext_orders"),
						Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}},
					})
				}
				return md, nil
			case *kmsg.ListGroupsRequest:
				resp := kmsg.NewPtrListGroupsResponse()
				return resp, nil
			case *kmsg.FindCoordinatorRequest:
				broker := peer.metadata().Brokers[0]
				resp := kmsg.NewPtrFindCoordinatorResponse()
				resp.NodeID = 1
				resp.Host = broker.Host
				resp.Port = broker.Port
				resp.Coordinators = []kmsg.FindCoordinatorResponseCoordinator{{Key: r.CoordinatorKey, NodeID: 1, Host: broker.Host, Port: broker.Port}}
				return resp, nil
			case *kmsg.DescribeGroupsRequest:
				resp := kmsg.NewPtrDescribeGroupsResponse()
				for _, g := range r.Groups {
					resp.Groups = append(resp.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
				}
				return resp, nil
			case *kmsg.OffsetFetchRequest:
				topics := []kmsg.OffsetFetchResponseGroupTopic{{Topic: "orders", Partitions: []kmsg.OffsetFetchResponseGroupTopicPartition{{Partition: 0, Offset: 4}}}}
				mu.Lock()
				ext := appended
				mu.Unlock()
				if ext {
					topics = append(topics, kmsg.OffsetFetchResponseGroupTopic{Topic: "ext_orders", Partitions: []kmsg.OffsetFetchResponseGroupTopicPartition{{Partition: 0, Offset: 4}}})
				}
				resp := kmsg.NewPtrOffsetFetchResponse()
				resp.Groups = []kmsg.OffsetFetchResponseGroup{{Group: "g-ext", Topics: topics}}
				return resp, nil
			case *kmsg.ListOffsetsRequest:
				resp := kmsg.NewPtrListOffsetsResponse()
				for _, topic := range r.Topics {
					rt := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
					for _, p := range topic.Partitions {
						off := int64(10)
						if p.Timestamp == -2 {
							off = 0
						}
						rt.Partitions = append(rt.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: off})
					}
					resp.Topics = append(resp.Topics, rt)
				}
				return resp, nil
			default:
				return nil, fmt.Errorf("unexpected ext API %d", req.Key())
			}
		})
		peer.mu.Lock()
		peer.apiMax = map[int16]int16{9: 10}
		peer.mu.Unlock()

		c, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		if _, err := c.Overview(context.Background()); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		appended = true
		mu.Unlock()
		d, err := c.DescribeGroup(context.Background(), "g-ext")
		if err != nil || d.TotalLag != 12 || len(d.Offsets) != 2 {
			t.Fatalf("expected immediate lag=12 across orders+ext_orders, got %+v err=%v", d, err)
		}
	})
}
