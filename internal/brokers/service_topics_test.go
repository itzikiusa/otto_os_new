package brokers

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestServiceTopicReadsWritesAndAcknowledgedProduceUseActualPackets(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	var mu sync.Mutex
	policy := "delete"
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListGroupsRequest:
			return kmsg.NewPtrListGroupsResponse(), nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				item := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, partition := range topic.Partitions {
					offset := int64(8)
					if partition.Timestamp == -2 {
						offset = 2
					}
					item.Partitions = append(item.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: partition.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, item)
			}
			return out, nil
		case *kmsg.DescribeConfigsRequest:
			out := kmsg.NewPtrDescribeConfigsResponse()
			mu.Lock()
			value := policy
			mu.Unlock()
			for _, resource := range r.Resources {
				out.Resources = append(out.Resources, kmsg.DescribeConfigsResponseResource{ResourceType: resource.ResourceType, ResourceName: resource.ResourceName, Configs: []kmsg.DescribeConfigsResponseResourceConfig{{Name: "cleanup.policy", Value: &value, Source: 1}}})
			}
			return out, nil
		case *kmsg.AlterConfigsRequest:
			out := kmsg.NewPtrAlterConfigsResponse()
			mu.Lock()
			defer mu.Unlock()
			for _, resource := range r.Resources {
				for _, config := range resource.Configs {
					if config.Name == "cleanup.policy" && config.Value != nil {
						policy = *config.Value
					}
				}
				out.Resources = append(out.Resources, kmsg.AlterConfigsResponseResource{ResourceType: resource.ResourceType, ResourceName: resource.ResourceName})
			}
			return out, nil
		case *kmsg.CreateTopicsRequest:
			if r.Topics[0].NumPartitions != 1 || r.Topics[0].ReplicationFactor != 1 {
				return nil, fmt.Errorf("source counts not clamped")
			}
			out := kmsg.NewPtrCreateTopicsResponse()
			out.Topics = []kmsg.CreateTopicsResponseTopic{{Topic: r.Topics[0].Topic}}
			return out, nil
		case *kmsg.DeleteTopicsRequest:
			out := kmsg.NewPtrDeleteTopicsResponse()
			out.Topics = []kmsg.DeleteTopicsResponseTopic{{Topic: kmsg.StringPtr("new-fixture")}}
			return out, nil
		case *kmsg.ProduceRequest:
			record := kafkaPeerRecord(t, r)
			if string(record.Value) != "fixture payload" {
				return nil, fmt.Errorf("producer transformed value")
			}
			return kafkaPeerProduceResponse(r), nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})
	cluster := serviceCluster(t, svc, user, peer.Address())
	ctx := context.Background()
	if overview, err := svc.Overview(ctx, cluster.ID); err != nil || len(overview.Brokers) != 1 || overview.ControllerID != -1 {
		t.Fatal(overview, err)
	}
	if detail, err := svc.TopicDetail(ctx, cluster.ID, "fixture"); err != nil || detail.Name != "fixture" || detail.MessageCount != 6 || len(detail.Partitions) != 1 || len(detail.Configs) != 1 {
		t.Fatal(detail, err)
	}
	if stats, err := svc.TopicStats(ctx, cluster.ID, "fixture"); err != nil || stats.MessageCount != 6 || stats.CleanupPolicy == nil || *stats.CleanupPolicy != "delete" {
		t.Fatal(stats, err)
	}
	if configs, err := svc.TopicConfigs(ctx, cluster.ID, "fixture"); err != nil || len(configs) != 1 {
		t.Fatal(configs, err)
	}
	if configs, err := svc.AlterConfigs(ctx, cluster.ID, "fixture", []ConfigKV{{Name: "cleanup.policy", Value: "compact"}}); err != nil || len(configs) != 1 || configs[0].Value == nil || *configs[0].Value != "compact" {
		t.Fatal(configs, err)
	}
	created, err := svc.CreateTopic(ctx, cluster.ID, CreateTopicReq{Name: "new-fixture", Partitions: 0, ReplicationFactor: 0})
	if err != nil || created.Partitions != 1 || created.ReplicationFactor != 1 || created.MessageCount != 0 || created.CleanupPolicy != nil {
		t.Fatal(created, err)
	}
	if err = svc.DeleteTopic(ctx, cluster.ID, "new-fixture"); err != nil {
		t.Fatal(err)
	}
	if produced, err := svc.Produce(ctx, cluster.ID, "fixture", ProduceReq{Value: "fixture payload"}); err != nil || produced.Offset != 42 {
		t.Fatal(produced, err)
	}
}
