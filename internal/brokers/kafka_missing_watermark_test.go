package brokers

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestSourceKafkaMissingWatermarkIsErrorNotZeroLag(t *testing.T) {
	var mode atomic.Int32
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			md := peer.metadata()
			md.Topics[0].Topic = kmsg.StringPtr("orders")
			p := md.Topics[0].Partitions[0]
			p.Partition = 1
			md.Topics[0].Partitions = append(md.Topics[0].Partitions, p)
			return md, nil
		case *kmsg.FindCoordinatorRequest:
			md := peer.metadata()
			out := kmsg.NewPtrFindCoordinatorResponse()
			out.NodeID = 1
			out.Host = md.Brokers[0].Host
			out.Port = md.Brokers[0].Port
			return out, nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			out.Groups = []kmsg.DescribeGroupsResponseGroup{{Group: "orders", State: "Empty", ProtocolType: "consumer"}}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			p := int32(0)
			if mode.Load() == 2 {
				p = 1
			}
			out := kmsg.NewPtrOffsetFetchResponse()
			out.Topics = []kmsg.OffsetFetchResponseTopic{{Topic: "orders", Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: p, Offset: 100}}}}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				target := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					part := kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, ErrorCode: 29}
					if mode.Load() == 1 && p.Partition == 0 {
						part.ErrorCode = 0
						if p.Timestamp == -1 {
							part.Offset = 1000
						}
					}
					target.Partitions = append(target.Partitions, part)
				}
				out.Topics = append(out.Topics, target)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected missing-watermark API %d", req.Key())
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = c.DescribeGroup(context.Background(), "orders"); e == nil {
		t.Fatal("missing offsets became zero lag")
	}
	mode.Store(1)
	offsets, e := c.DescribeGroup(context.Background(), "orders")
	if e != nil || len(offsets.Offsets) != 1 {
		t.Fatal(offsets, e)
	}
	offset := offsets.Offsets[0]
	if offset.HighWatermark != 1000 {
		t.Fatal(offset)
	}
	if offset.Lag != 900 {
		t.Fatal(offset)
	}
	mode.Store(2)
	if _, e = c.DescribeGroup(context.Background(), "orders"); e == nil {
		t.Fatal("another partition borrowed first partition watermarks")
	}
	key := TopicPartition{Topic: "orders", Partition: 0}
	wm := map[TopicPartition]KafkaWatermark{key: {0, 1000}}
	if _, e = completeKafkaMessageCount([]TopicPartition{key, {Topic: "orders", Partition: 1}}, wm); e == nil {
		t.Fatal("partial count was presented as complete")
	}
	count, e := completeKafkaMessageCount([]TopicPartition{key}, wm)
	if e != nil || count != 1000 {
		t.Fatal(count, e)
	}
}
