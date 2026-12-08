package brokers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/core"
)

// TestKafkaDescribeGroupSharedDeadlineAndCancelFastFail verifies that DescribeGroup
// propagates one shared deadline across DescribeGroups -> OffsetFetch -> BatchWatermarks
// and that a canceled context during NULL-topics OffsetFetch returns immediately
// without falling back to all-topics metadata or explicit partition OffsetFetch.
func TestKafkaDescribeGroupSharedDeadlineAndCancelFastFail(t *testing.T) {
	t.Run("shared_deadline_bounds_watermarks", func(t *testing.T) {
		var listOffsetsStarted atomic.Int32
		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				md := peer.metadata()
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
				resp.Groups = []kmsg.OffsetFetchResponseGroup{{
					Group: "cg-deadline",
					Topics: []kmsg.OffsetFetchResponseGroupTopic{{
						Topic:      "orders",
						Partitions: []kmsg.OffsetFetchResponseGroupTopicPartition{{Partition: 0, Offset: 3}},
					}},
				}}
				return resp, nil
			case *kmsg.ListOffsetsRequest:
				listOffsetsStarted.Add(1)
				time.Sleep(450 * time.Millisecond)
				return kmsg.NewPtrListOffsetsResponse(), nil
			default:
				return nil, fmt.Errorf("unexpected API %d", req.Key())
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

		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_, err = c.DescribeGroup(ctx, "cg-deadline")
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected deadline error when ListOffsets stalls past shared caller deadline")
		}
		if elapsed > 2*time.Second {
			t.Fatalf("DescribeGroup did not honor shared caller deadline: elapsed=%v", elapsed)
		}
		if listOffsetsStarted.Load() < 1 {
			t.Fatalf("expected ListOffsets stage to be reached before timeout")
		}
	})

	t.Run("canceled_offsetfetch_does_not_fallback_to_metadata", func(t *testing.T) {
		var metaHits atomic.Int32
		var offsetFetchHits atomic.Int32
		var peer *kafkaProtocolPeer
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				if r.Topics == nil {
					metaHits.Add(1)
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
				offsetFetchHits.Add(1)
				cancel()
				time.Sleep(50 * time.Millisecond)
				return kmsg.NewPtrOffsetFetchResponse(), nil
			default:
				return nil, fmt.Errorf("unexpected API %d", req.Key())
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

		_, err = c.DescribeGroup(ctx, "cg-cancel")
		if err == nil {
			t.Fatal("expected canceled error from DescribeGroup")
		}
		if metaHits.Load() != 0 || offsetFetchHits.Load() != 1 {
			t.Fatalf("canceled NULL OffsetFetch triggered fallback: metaHits=%d offsetFetchHits=%d", metaHits.Load(), offsetFetchHits.Load())
		}
	})
}

// TestKafkaDescribeGroupBoundedSlogOutcomeLabels verifies that DescribeGroup emits
// the exact bounded slog diagnostic outcome enum (null_offsetfetch_ok, auth_denied,
// legacy_explicit_fallback).
func TestKafkaDescribeGroupBoundedSlogOutcomeLabels(t *testing.T) {
	cases := []struct {
		name        string
		apiMax9     int16
		aclCode     int16
		wantOutcome string
		wantErr     bool
	}{
		{name: "null_ok", apiMax9: 10, wantOutcome: "null_offsetfetch_ok"},
		{name: "auth_denied", apiMax9: 10, aclCode: 30, wantOutcome: "auth_denied", wantErr: true},
		{name: "legacy_fallback", apiMax9: 1, wantOutcome: "legacy_explicit_fallback"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(prev) })

			var peer *kafkaProtocolPeer
			peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
				switch r := req.(type) {
				case *kmsg.MetadataRequest:
					md := peer.metadata()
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
					if r.Version >= 8 {
						if tc.aclCode != 0 {
							resp.Groups = []kmsg.OffsetFetchResponseGroup{{Group: "cg-slog", ErrorCode: tc.aclCode}}
							return resp, nil
						}
						resp.Groups = []kmsg.OffsetFetchResponseGroup{{
							Group: "cg-slog",
							Topics: []kmsg.OffsetFetchResponseGroupTopic{{
								Topic:      "orders",
								Partitions: []kmsg.OffsetFetchResponseGroupTopicPartition{{Partition: 0, Offset: 4}},
							}},
						}}
						return resp, nil
					}
					resp.Topics = []kmsg.OffsetFetchResponseTopic{{
						Topic:      "orders",
						Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 4}},
					}}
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

			_, err = c.DescribeGroup(context.Background(), "cg-slog")
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.name, err)
			}

			found := ""
			for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
				if line == "" {
					continue
				}
				var rec map[string]any
				if json.Unmarshal([]byte(line), &rec) == nil {
					if v, ok := rec["kafka_offsetfetch_outcome"].(string); ok {
						found = v
					}
				}
			}
			if found != tc.wantOutcome {
				t.Fatalf("kafka_offsetfetch_outcome=%q, want %q (logs=%s)", found, tc.wantOutcome, logBuf.String())
			}
		})
	}
}

// TestKafkaListGroupsDeterministicAndACL30Error verifies deterministic GroupID sorting
// under concurrent shard fan-out and clean core.Forbidden propagation on ACL 30.
func TestKafkaListGroupsDeterministicAndACL30Error(t *testing.T) {
	t.Run("deterministic_sorted_order", func(t *testing.T) {
		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return peer.metadata(), nil
			case *kmsg.ListGroupsRequest:
				resp := kmsg.NewPtrListGroupsResponse()
				resp.Groups = []kmsg.ListGroupsResponseGroup{
					{Group: "z-group", ProtocolType: "consumer"},
					{Group: "a-group", ProtocolType: "consumer"},
					{Group: "m-group", ProtocolType: "consumer"},
				}
				return resp, nil
			case *kmsg.DescribeGroupsRequest:
				resp := kmsg.NewPtrDescribeGroupsResponse()
				for _, g := range r.Groups {
					resp.Groups = append(resp.Groups, kmsg.DescribeGroupsResponseGroup{
						Group: g, State: "Stable", ProtocolType: "consumer",
					})
				}
				return resp, nil
			default:
				return nil, fmt.Errorf("unexpected API %d", req.Key())
			}
		})
		c, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)

		groups, err := c.ListGroups(context.Background())
		if err != nil {
			t.Fatalf("ListGroups failed: %v", err)
		}
		if len(groups) != 3 || groups[0].GroupID != "a-group" || groups[1].GroupID != "m-group" || groups[2].GroupID != "z-group" {
			t.Fatalf("unexpected group order: %+v", groups)
		}
	})

	t.Run("describe_acl_30_propagates_forbidden", func(t *testing.T) {
		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return peer.metadata(), nil
			case *kmsg.ListGroupsRequest:
				resp := kmsg.NewPtrListGroupsResponse()
				resp.Groups = []kmsg.ListGroupsResponseGroup{{Group: "denied-group", ProtocolType: "consumer"}}
				return resp, nil
			case *kmsg.DescribeGroupsRequest:
				resp := kmsg.NewPtrDescribeGroupsResponse()
				for _, g := range r.Groups {
					resp.Groups = append(resp.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, ErrorCode: 30})
				}
				return resp, nil
			default:
				return nil, fmt.Errorf("unexpected API %d", req.Key())
			}
		})
		c, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)

		_, err = c.ListGroups(context.Background())
		var ce core.Error
		if !errors.As(err, &ce) || ce.Kind != core.Forbidden {
			t.Fatalf("expected core.Forbidden on DescribeGroups ACL 30, got %v", err)
		}
	})
}
