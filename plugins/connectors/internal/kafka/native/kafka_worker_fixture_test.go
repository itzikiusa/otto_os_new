package native

import (
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"

	"github.com/twmb/franz-go/pkg/kmsg"
)

// TestKafkaWorkerProtocolPeer is also an external fixture for the Rust
// saved-profile HTTP test. The caller closes stdin when the test is done.
func TestKafkaWorkerProtocolPeer(t *testing.T) {
	if os.Getenv("OTTO_KAFKA_RUN_PROTOCOL_PEER") != "1" {
		t.Skip("used by the host's saved-profile integration fixture")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := int32(listener.Addr().(*net.TCPAddr).Port)
	advanced := os.Getenv("OTTO_KAFKA_ADVANCED_PROTOCOL_PEER") == "1"
	stop := make(chan struct{})
	var authenticated atomic.Bool
	fetchBatch := kafkaFixtureBatch(5, 14, []kmsg.Record{
		{OffsetDelta: 1, Key: []byte("k"), Headers: []kmsg.Header{
			{Key: "duplicate"}, {Key: "duplicate", Value: []byte{}},
		}},
		{OffsetDelta: 3, Key: []byte{}, Value: []byte{}},
	})
	peer := newKafkaProtocolPeerListener(t, listener, func(request kmsg.Request) (kmsg.Response, error) {
		switch req := request.(type) {
		case *kmsg.SASLHandshakeRequest:
			if req.Mechanism != "PLAIN" {
				return nil, fmt.Errorf("expected PLAIN SASL handshake")
			}
			res := kmsg.NewPtrSASLHandshakeResponse()
			res.SupportedMechanisms = []string{"PLAIN"}
			return res, nil
		case *kmsg.SASLAuthenticateRequest:
			if string(req.SASLAuthBytes) != "\x00fixture-user\x00fixture-password" {
				return nil, fmt.Errorf("unexpected fixture authentication bytes")
			}
			authenticated.Store(true)
			return kmsg.NewPtrSASLAuthenticateResponse(), nil
		case *kmsg.MetadataRequest:
			if !authenticated.Load() {
				return nil, fmt.Errorf("metadata before SASL authentication")
			}
			res := kmsg.NewPtrMetadataResponse()
			res.Brokers = []kmsg.MetadataResponseBroker{{NodeID: 1, Host: "127.0.0.1", Port: port}}
			res.ClusterID = kmsg.StringPtr("fixture-cluster")
			res.ControllerID = 1
			for _, name := range []string{"fixture", "__internal", "denied"} {
				if req.Topics != nil && !kafkaFixtureRequestsTopic(req, name) {
					continue
				}
				res.Topics = append(res.Topics, kmsg.MetadataResponseTopic{
					Topic: kmsg.StringPtr(name),
					Partitions: []kmsg.MetadataResponseTopicPartition{
						{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}},
					},
				})
				if name == "fixture" {
					res.Topics[len(res.Topics)-1].TopicID = kafkaFixtureTopicID
				}
			}
			return res, nil
		case *kmsg.ListGroupsRequest:
			res := kmsg.NewPtrListGroupsResponse()
			if advanced {
				res.Groups = []kmsg.ListGroupsResponseGroup{{Group: "fixture-group", ProtocolType: "consumer"}}
			}
			return res, nil
		case *kmsg.FindCoordinatorRequest:
			res := kmsg.NewPtrFindCoordinatorResponse()
			res.NodeID, res.Host, res.Port = 1, "127.0.0.1", port
			return res, nil
		case *kmsg.DescribeGroupsRequest:
			res := kmsg.NewPtrDescribeGroupsResponse()
			for _, group := range req.Groups {
				if group == "fixture-group" {
					res.Groups = append(res.Groups, kmsg.DescribeGroupsResponseGroup{
						Group: group, State: "Stable", ProtocolType: "consumer", Protocol: "range",
						Members: []kmsg.DescribeGroupsResponseGroupMember{{MemberID: "fixture-member"}},
					})
				}
			}
			return res, nil
		case *kmsg.OffsetFetchRequest:
			res := kmsg.NewPtrOffsetFetchResponse()
			switch req.Group {
			case "denied":
				res.ErrorCode = 30 // GROUP_AUTHORIZATION_FAILED
				return res, nil
			case "fixture-group":
				if req.Topics != nil {
					return nil, fmt.Errorf("successful all-offsets lookup fetched explicit partitions")
				}
			default:
				return nil, fmt.Errorf("unexpected fixture group")
			}
			res.Topics = []kmsg.OffsetFetchResponseTopic{
				{Topic: "fixture", Partitions: []kmsg.OffsetFetchResponseTopicPartition{
					{Partition: 0, Offset: 7}, {Partition: 1, Offset: 4, ErrorCode: 29},
				}},
				{Topic: "__internal", Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 7}}},
			}
			return res, nil
		case *kmsg.ListOffsetsRequest:
			res := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range req.Topics {
				value := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, partition := range topic.Partitions {
					offset := int64(15)
					if partition.Timestamp == -2 {
						offset = 5
					}
					value.Partitions = append(value.Partitions, kmsg.ListOffsetsResponseTopicPartition{
						Partition: partition.Partition, Offset: offset,
					})
				}
				res.Topics = append(res.Topics, value)
			}
			return res, nil
		case *kmsg.DescribeConfigsRequest:
			res := kmsg.NewPtrDescribeConfigsResponse()
			for _, resource := range req.Resources {
				value := kmsg.DescribeConfigsResponseResource{
					ResourceType: resource.ResourceType, ResourceName: resource.ResourceName,
				}
				if resource.ResourceName == "denied" {
					value.ErrorCode = 29 // TOPIC_AUTHORIZATION_FAILED
				} else {
					value.Configs = []kmsg.DescribeConfigsResponseResourceConfig{
						{Name: "cleanup.policy", Value: kmsg.StringPtr("compact,delete"), Source: 1},
					}
				}
				res.Resources = append(res.Resources, value)
			}
			return res, nil
		case *kmsg.FetchRequest:
			part := req.Topics[0].Partitions[0]
			if part.FetchOffset == 10 {
				fmt.Println("blocked_fetch")
				<-stop
			}
			res := kmsg.NewPtrFetchResponse()
			res.Topics = []kmsg.FetchResponseTopic{
				{Topic: "fixture", TopicID: kafkaFixtureTopicID, Partitions: []kmsg.FetchResponseTopicPartition{
					{Partition: 0, HighWatermark: 15, LogStartOffset: 5, LastStableOffset: 15, RecordBatches: fetchBatch},
				}},
			}
			return res, nil
		}
		return nil, fmt.Errorf("unexpected Kafka fixture API %d", request.Key())
	})
	fmt.Println(peer.Address())
	_, err = io.Copy(io.Discard, os.Stdin)
	close(stop)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("metadata=%d offsets=%d configs=%d sasl=%t commits=%d fetch=%d\n",
		peer.count(3), peer.count(2), peer.count(32), authenticated.Load(), peer.count(9), peer.count(1))
}

func kafkaFixtureRequestsTopic(request *kmsg.MetadataRequest, topic string) bool {
	for _, request := range request.Topics {
		if request.Topic != nil && *request.Topic == topic {
			return true
		}
	}
	return false
}
