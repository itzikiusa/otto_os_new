package native

import (
	"context"
	"encoding/binary"
	"fmt"
	"github.com/twmb/franz-go/pkg/kmsg"
	"strings"
	"testing"
	"time"
)

func TestSourceKafkaAssignmentParsing(t *testing.T) {
	b := binary.BigEndian.AppendUint16(nil, 0)
	b = binary.BigEndian.AppendUint32(b, 1)
	b = binary.BigEndian.AppendUint16(b, 1)
	b = append(b, 't')
	b = binary.BigEndian.AppendUint32(b, 2)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = binary.BigEndian.AppendUint32(b, 1)
	got := ParseKafkaMemberAssignment(b)
	if len(got) != 2 || got[0].Topic != "t" || got[1].Partition != 1 {
		t.Fatal(got)
	}
	if len(ParseKafkaMemberAssignment([]byte{0})) != 0 {
		t.Fatal("malformed header")
	}
	prefix := ParseKafkaMemberAssignment(b[:len(b)-2])
	if len(prefix) != 1 || prefix[0].Partition != 0 {
		t.Fatal("source retains successfully decoded prefix", prefix)
	}
}

func TestKafkaGroupOffsetsAndPartialCommitActualWireNeverJoin(t *testing.T) {
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			md := peer.metadata()
			md.Topics[0].Partitions = append(md.Topics[0].Partitions, kmsg.MetadataResponseTopicPartition{Partition: 1, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}})
			return md, nil
		case *kmsg.ListGroupsRequest:
			out := kmsg.NewPtrListGroupsResponse()
			out.Groups = []kmsg.ListGroupsResponseGroup{{Group: "group", ProtocolType: "consumer"}}
			return out, nil
		case *kmsg.FindCoordinatorRequest:
			out := kmsg.NewPtrFindCoordinatorResponse()
			md := peer.metadata()
			out.NodeID = 1
			out.Host = md.Brokers[0].Host
			out.Port = md.Brokers[0].Port
			return out, nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			out.Groups = []kmsg.DescribeGroupsResponseGroup{{Group: "group", State: "Stable", ProtocolType: "consumer", Protocol: "range", Members: []kmsg.DescribeGroupsResponseGroupMember{{MemberID: "member", ClientID: "private-fixture", ClientHost: "fixture-host", MemberAssignment: []byte{0}}}}}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			out := kmsg.NewPtrOffsetFetchResponse()
			if r.Group == "group" && r.Topics == nil {
				out.ErrorCode = 35 // This broker rejects the all-offsets form.
				return out, nil
			}
			if r.Group != "group" || len(r.Topics) != 1 || len(r.Topics[0].Partitions) != 2 {
				return nil, fmt.Errorf("source committed selection differs")
			}
			out.Topics = []kmsg.OffsetFetchResponseTopic{{Topic: "fixture", Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 3}, {Partition: 1, Offset: -1001}}}}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				target := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(10)
					if p.Timestamp == -2 {
						offset = 0
					}
					target.Partitions = append(target.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, target)
			}
			return out, nil
		case *kmsg.OffsetCommitRequest:
			if r.Group != "group" || r.Generation != -1 || r.MemberID != "" || len(r.Topics) != 1 || len(r.Topics[0].Partitions) != 2 {
				return nil, fmt.Errorf("manual commit unexpectedly joined group")
			}
			out := kmsg.NewPtrOffsetCommitResponse()
			out.Topics = []kmsg.OffsetCommitResponseTopic{{Topic: "fixture", Partitions: []kmsg.OffsetCommitResponseTopicPartition{{Partition: 0}, {Partition: 1, ErrorCode: 29}}}}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected group API %d", req.Key())
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	groups, e := c.ListGroups(context.Background())
	if e != nil || len(groups) != 1 || groups[0].State != "Stable" || groups[0].Members != 1 {
		t.Fatal(groups, e)
	}
	detail, e := c.DescribeGroup(context.Background(), "group")
	if e != nil || detail.TotalLag != 7 || len(detail.Offsets) != 1 || len(detail.Members) != 1 || len(detail.Members[0].Assignments) != 0 {
		t.Fatal(detail, e)
	}
	if peer.count(9) != 2 {
		t.Fatal("old broker should receive an all-offset probe and one fallback")
	}
	failure := c.ResetOffsets(context.Background(), "group", map[TopicPartition]int64{{Topic: "fixture", Partition: 0}: 4, {Topic: "fixture", Partition: 1}: 5})
	if failure == nil || len(failure.PartitionErrors) != 1 || failure.PartitionErrors[0].Partition != 1 || !strings.Contains(failure.PartitionErrors[0].Error, "Offset fetch error: TopicAuthorizationFailed") || !strings.Contains(failure.IntoError().Error(), "the others were committed") {
		t.Fatal(failure)
	}
	for _, key := range []int16{11, 12, 14} {
		if peer.count(key) != 0 {
			t.Fatal("real group membership API sent", key)
		}
	}
	if len(c.groups) != 0 {
		t.Fatal("offset fetch unexpectedly spawned a per-group client", len(c.groups))
	}
}

func TestKafkaGroupACLFailureIsDistinctAndCacheable(t *testing.T) {
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		if req.Key() == 3 {
			return peer.metadata(), nil
		}
		if req.Key() == 16 {
			r := kmsg.NewPtrListGroupsResponse()
			r.ErrorCode = 30
			return r, nil
		}
		return nil, fmt.Errorf("unexpected ACL API")
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	_, e = c.ListGroups(context.Background())
	if e == nil || e.Error() != "forbidden: "+GroupACLDenied {
		t.Fatal(e)
	}
}

func TestKafkaOffsetFetchUsesSourceMaximumV9AndModernGroups(t *testing.T) {
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.FindCoordinatorRequest:
			out := kmsg.NewPtrFindCoordinatorResponse()
			md := peer.metadata()
			out.NodeID = 1
			out.Host = md.Brokers[0].Host
			out.Port = md.Brokers[0].Port
			return out, nil
		case *kmsg.OffsetFetchRequest:
			if r.Version != 9 || len(r.Groups) != 1 || r.Groups[0].Group != "group" || r.Groups[0].MemberEpoch != -1 || r.Groups[0].MemberID != nil || len(r.Groups[0].Topics) != 1 || r.Groups[0].Topics[0].Topic != "fixture" {
				return nil, fmt.Errorf("source OffsetFetch v9/groups differ (version %d)", r.Version)
			}
			out := kmsg.NewPtrOffsetFetchResponse()
			out.Groups = []kmsg.OffsetFetchResponseGroup{{Group: "group", Topics: []kmsg.OffsetFetchResponseGroupTopic{{Topic: "fixture", Partitions: []kmsg.OffsetFetchResponseGroupTopicPartition{{Partition: 0, Offset: 7}}}}}}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected modern group API %d", req.Key())
	})
	peer.mu.Lock()
	peer.apiMax = map[int16]int16{9: 10}
	peer.mu.Unlock()
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	values, e := c.committedOffsets(ctx, "group", []TopicPartition{{Topic: "fixture", Partition: 0}})
	if e != nil || values[TopicPartition{Topic: "fixture", Partition: 0}] != 7 {
		t.Fatal(values, e)
	}
}

func TestKafkaOffsetFetchV1FallsBackFromEmptySelection(t *testing.T) {
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.FindCoordinatorRequest:
			broker := peer.metadata().Brokers[0]
			response := kmsg.NewPtrFindCoordinatorResponse()
			response.NodeID, response.Host, response.Port = broker.NodeID, broker.Host, broker.Port
			return response, nil
		case *kmsg.OffsetFetchRequest:
			response := kmsg.NewPtrOffsetFetchResponse()
			if len(r.Topics) != 0 {
				response.Topics = []kmsg.OffsetFetchResponseTopic{{
					Topic: r.Topics[0].Topic,
					Partitions: []kmsg.OffsetFetchResponseTopicPartition{{
						Partition: r.Topics[0].Partitions[0], Offset: 7,
					}},
				}}
			}
			return response, nil
		}
		return nil, fmt.Errorf("unexpected legacy group API %d", req.Key())
	})
	peer.mu.Lock()
	peer.apiMax = map[int16]int16{9: 1}
	peer.mu.Unlock()
	client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	target := TopicPartition{Topic: "fixture", Partition: 0}
	values, err := client.GroupCommittedOffsets(context.Background(), "group", []TopicPartition{target})
	if err != nil || values[target] != 7 || peer.count(9) != 2 {
		t.Fatal(values, err, peer.count(9))
	}
}

func TestKafkaResolveOffsetSourceClampTimestampAndSentinels(t *testing.T) {
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		if req.Key() == 3 {
			return peer.metadata(), nil
		}
		r, ok := req.(*kmsg.ListOffsetsRequest)
		if !ok {
			return nil, fmt.Errorf("unexpected reset resolution API")
		}
		out := kmsg.NewPtrListOffsetsResponse()
		for _, topic := range r.Topics {
			row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
			for _, p := range topic.Partitions {
				offset := p.Timestamp
				switch p.Timestamp {
				case -2:
					offset = 2
				case -1:
					offset = 10
				case 100:
					offset = -1
				case 101:
					offset = -1001
				case 102:
					offset = 7
				}
				row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
			}
			out.Topics = append(out.Topics, row)
		}
		return out, nil
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	for _, tc := range []struct {
		mode      OffsetResetMode
		timestamp *int64
		want      int64
	}{{OffsetResetMode{Mode: "earliest"}, nil, 2}, {OffsetResetMode{Mode: "latest"}, nil, 10}, {OffsetResetMode{Mode: "offset", Offset: -9}, nil, 2}, {OffsetResetMode{Mode: "offset", Offset: 99}, nil, 10}} {
		value, e := c.ResolveOffset(context.Background(), "fixture", 0, tc.mode, tc.timestamp)
		if e != nil || value != tc.want {
			t.Fatal(value, e, tc.want)
		}
	}
	for _, tc := range []struct{ timestamp, want int64 }{{100, 10}, {101, 2}, {102, 7}} {
		value, e := c.ResolveOffset(context.Background(), "fixture", 0, OffsetResetMode{Mode: "timestamp"}, &tc.timestamp)
		if e != nil || value != tc.want {
			t.Fatal(value, e, tc.want)
		}
	}
	invalid := int64(-1)
	if _, e = c.ResolveOffset(context.Background(), "fixture", 0, OffsetResetMode{Mode: "timestamp"}, &invalid); e == nil || !strings.Contains(e.Error(), "Set partition offset error") {
		t.Fatal(e)
	}
}
