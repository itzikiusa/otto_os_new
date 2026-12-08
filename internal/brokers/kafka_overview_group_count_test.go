package brokers

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestKafkaOverviewCountsGroupsWithoutDescribeGroupsFanOut(t *testing.T) {
	var listCalls, describeCalls atomic.Int32
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListGroupsRequest:
			listCalls.Add(1)
			resp := kmsg.NewPtrListGroupsResponse()
			resp.Groups = []kmsg.ListGroupsResponseGroup{
				{Group: "g-alpha", ProtocolType: "consumer"},
				{Group: "g-beta", ProtocolType: "consumer"},
				{Group: "g-gamma", ProtocolType: "consumer"},
			}
			return resp, nil
		case *kmsg.DescribeGroupsRequest:
			describeCalls.Add(1)
			resp := kmsg.NewPtrDescribeGroupsResponse()
			for _, id := range r.Groups {
				resp.Groups = append(resp.Groups, kmsg.DescribeGroupsResponseGroup{
					Group:        id,
					State:        "Stable",
					ProtocolType: "consumer",
				})
			}
			return resp, nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})

	client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	overview, err := client.Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview failed: %v", err)
	}
	if overview.ConsumerGroupCount != 3 {
		t.Fatalf("ConsumerGroupCount = %d, want 3", overview.ConsumerGroupCount)
	}
	if listCalls.Load() < 1 {
		t.Fatalf("expected >= 1 ListGroups RPC, got %d", listCalls.Load())
	}
	if describeCalls.Load() != 0 {
		t.Fatalf("Overview issued %d DescribeGroups RPCs, want 0", describeCalls.Load())
	}

	// Verify ListGroups itself still performs DescribeGroups for full GroupSummary details.
	groups, err := client.ListGroups(context.Background())
	if err != nil {
		t.Fatalf("ListGroups failed: %v", err)
	}
	if len(groups) != 3 || describeCalls.Load() < 1 {
		t.Fatalf("ListGroups returned %d groups with %d DescribeGroups calls", len(groups), describeCalls.Load())
	}
}

func TestKafkaOverviewGroupCountSwallowsACL30WithoutDescribeGroups(t *testing.T) {
	var describeCalls atomic.Int32
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListGroupsRequest:
			resp := kmsg.NewPtrListGroupsResponse()
			resp.ErrorCode = 30
			return resp, nil
		case *kmsg.DescribeGroupsRequest:
			describeCalls.Add(1)
			return kmsg.NewPtrDescribeGroupsResponse(), nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})

	client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	overview, err := client.Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview failed on ListGroups ACL 30: %v", err)
	}
	if overview.ConsumerGroupCount != 0 {
		t.Fatalf("ConsumerGroupCount = %d, want 0 on ACL error", overview.ConsumerGroupCount)
	}
	if describeCalls.Load() != 0 {
		t.Fatalf("Overview issued %d DescribeGroups RPCs on ACL error, want 0", describeCalls.Load())
	}
}
