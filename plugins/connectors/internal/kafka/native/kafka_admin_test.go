package native

import (
	"context"
	"errors"
	"fmt"
	"github.com/twmb/franz-go/pkg/kmsg"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSourceKafkaErrorHeadlinesAndCodeDescriptions(t *testing.T) {
	if got := kafkaCodeError(2, "Message production error").Error(); got != "upstream: kafka: Message production error: InvalidMessage (Broker: Invalid message)" {
		t.Fatal(got)
	}

	text := kafkaCodeError(-195, "Admin operation error").Error()
	if !strings.Contains(text, "can't reach the brokers") || strings.Contains(text, "AdminOp") || strings.Contains(text, "BrokerTransportFailure") {
		t.Fatal(text)
	}
	if got := topicOperationError("create", "orders", 44).Error(); got != "upstream: create topic orders: the broker's topic policy rejected this change" {
		t.Fatal(got)
	}
	if got := kafkaCodeText(2); got != "Broker: Invalid message" {
		t.Fatal(got)
	}
}

func TestKafkaSourceAdminConstructorBoundsAndNul(t *testing.T) {
	c := kafkaRuntimeFixture(t)
	for _, tc := range []struct {
		req  CreateTopicReq
		want string
	}{{CreateTopicReq{Name: "fixture", Partitions: 100001}, "upstream: kafka: Admin operation creation error: num_partitions out of expected range 1..100000 or -1 for broker default"}, {CreateTopicReq{Name: "fixture", ReplicationFactor: 10001}, "upstream: kafka: Admin operation creation error: replication_factor out of expected range -1..10000"}, {CreateTopicReq{Name: "fixture\x00bad"}, "upstream: kafka: FFI nul error"}} {
		e := c.CreateTopic(context.Background(), tc.req)
		if e == nil || e.Error() != tc.want {
			t.Fatal(e, tc.want)
		}
	}
}

func TestKafkaAdminActualRequestsAndSourceConfigMerge(t *testing.T) {
	var peer *kafkaProtocolPeer
	var mu sync.Mutex
	var altered map[string]string
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.CreateTopicsRequest:
			if r.TimeoutMillis != 20000 || len(r.Topics) != 1 || r.Topics[0].NumPartitions != 1 || r.Topics[0].ReplicationFactor != 1 || r.ValidateOnly {
				return nil, fmt.Errorf("source create defaults/options differ")
			}
			out := kmsg.NewPtrCreateTopicsResponse()
			out.Topics = []kmsg.CreateTopicsResponseTopic{{Topic: r.Topics[0].Topic}}
			return out, nil
		case *kmsg.DeleteTopicsRequest:
			if r.TimeoutMillis != 20000 || len(r.TopicNames) != 1 || r.TopicNames[0] != "fixture" {
				return nil, fmt.Errorf("source delete request differs")
			}
			out := kmsg.NewPtrDeleteTopicsResponse()
			out.Topics = []kmsg.DeleteTopicsResponseTopic{{Topic: kmsg.StringPtr("fixture")}}
			return out, nil
		case *kmsg.DescribeConfigsRequest:
			out := kmsg.NewPtrDescribeConfigsResponse()
			for _, resource := range r.Resources {
				if resource.ResourceType != 2 {
					return nil, fmt.Errorf("wrong config resource")
				}
				out.Resources = append(out.Resources, kmsg.DescribeConfigsResponseResource{ResourceType: 2, ResourceName: resource.ResourceName, Configs: []kmsg.DescribeConfigsResponseResourceConfig{{Name: "z", Value: kmsg.StringPtr("retained"), Source: 1}, {Name: "a", Value: kmsg.StringPtr("default"), Source: 5}, {Name: "secret", Value: nil, Source: 1, IsSensitive: true}, {Name: "cleanup.policy", Value: kmsg.StringPtr("compact"), Source: 1}}})
			}
			return out, nil
		case *kmsg.AlterConfigsRequest:
			if r.ValidateOnly || len(r.Resources) != 1 {
				return nil, fmt.Errorf("source full replacement differs")
			}
			values := map[string]string{}
			for _, c := range r.Resources[0].Configs {
				if c.Value == nil {
					return nil, fmt.Errorf("unexpected null update")
				}
				values[c.Name] = *c.Value
			}
			mu.Lock()
			altered = values
			mu.Unlock()
			out := kmsg.NewPtrAlterConfigsResponse()
			out.Resources = []kmsg.AlterConfigsResponseResource{{ResourceType: 2, ResourceName: "fixture"}}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected admin API %d", req.Key())
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx := context.Background()
	if e = c.CreateTopic(ctx, CreateTopicReq{Name: "fixture"}); e != nil {
		t.Fatal(e)
	}
	configs, e := c.TopicConfigs(ctx, "fixture")
	if e != nil {
		t.Fatal(e)
	}
	if len(configs) != 4 || configs[0].Name != "a" || !configs[0].IsDefault || configs[0].Source != "Default" || configs[2].Value != nil || !configs[2].IsSensitive {
		t.Fatal(configs)
	}
	if e = c.AlterTopicConfigs(ctx, "fixture", []ConfigKV{{Name: "cleanup.policy", Value: "delete"}}); e == nil || !strings.Contains(e.Error(), "nothing was changed") {
		t.Fatalf("withheld override must refuse before a write: %v", e)
	}
	mu.Lock()
	unexpected := altered
	mu.Unlock()
	if unexpected != nil {
		t.Fatalf("unexpected mutation: %v", unexpected)
	}
	if e = c.AlterTopicConfigs(ctx, "fixture", []ConfigKV{{Name: "secret", Value: "rotated"}, {Name: "cleanup.policy", Value: "delete"}, {Name: "added", Value: "one"}, {Name: "added", Value: "two"}}); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	got := altered
	mu.Unlock()
	if !reflect.DeepEqual(got, map[string]string{"z": "retained", "cleanup.policy": "delete", "added": "two", "secret": "rotated"}) {
		t.Fatal("dynamic overrides reset", got)
	}
	if e = c.DeleteTopic(ctx, "fixture"); e != nil {
		t.Fatal(e)
	}
	if c.admin == nil || c.producer != nil {
		t.Fatal("admin initialized unrelated producer")
	}
}

func TestKafkaAdminTopicErrorsRemainTyped(t *testing.T) {
	for _, tc := range []struct {
		code int16
		want string
	}{{36, "conflict: topic fixture already exists"}, {3, "not found: topic fixture not found"}, {37, "upstream: create topic fixture: invalid partition count for this topic"}} {
		t.Run(fmt.Sprint(tc.code), func(t *testing.T) {
			var peer *kafkaProtocolPeer
			peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
				switch r := req.(type) {
				case *kmsg.MetadataRequest:
					return peer.metadata(), nil
				case *kmsg.CreateTopicsRequest:
					out := kmsg.NewPtrCreateTopicsResponse()
					out.Topics = []kmsg.CreateTopicsResponseTopic{{Topic: r.Topics[0].Topic, ErrorCode: tc.code}}
					return out, nil
				}
				return nil, fmt.Errorf("unexpected error fixture API %d", req.Key())
			})
			c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			e = c.CreateTopic(context.Background(), CreateTopicReq{Name: "fixture"})
			if e == nil || e.Error() != tc.want {
				t.Fatal(e, tc.want)
			}
		})
	}
}

func TestKafkaAdminRefusesIncompleteDescribe(t *testing.T) {
	for _, test := range []struct {
		name         string
		current      []kmsg.DescribeConfigsResponseResource
		want         string
		unknownTopic bool
	}{
		{name: "missing", want: "the broker returned no config for fixture; nothing was changed"},
		{name: "refused", current: []kmsg.DescribeConfigsResponseResource{{ResourceType: 2, ResourceName: "fixture", ErrorCode: 29}}, want: "could not read the current config of fixture"},
		{name: "unknown topic", current: []kmsg.DescribeConfigsResponseResource{{ResourceType: 2, ResourceName: "fixture", ErrorCode: 3}}, want: ErrUnknownTopicBeforeWrite.Error(), unknownTopic: true},
		{name: "unknown unrelated topic", current: []kmsg.DescribeConfigsResponseResource{{ResourceType: 2, ResourceName: "other", ErrorCode: 3}}, want: "the broker returned no config for fixture"},
		{name: "ambiguous reply", current: []kmsg.DescribeConfigsResponseResource{
			{ResourceType: 2, ResourceName: "fixture", ErrorCode: 3}, {ResourceType: 2, ResourceName: "fixture"},
		}, want: "could not read the current config of fixture"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var peer *kafkaProtocolPeer
			var writes atomic.Int32
			peer = newKafkaProtocolPeer(t, func(request kmsg.Request) (kmsg.Response, error) {
				switch request.(type) {
				case *kmsg.MetadataRequest:
					return peer.metadata(), nil
				case *kmsg.DescribeConfigsRequest:
					reply := kmsg.NewPtrDescribeConfigsResponse()
					reply.Resources = test.current
					return reply, nil
				case *kmsg.AlterConfigsRequest:
					writes.Add(1)
					return kmsg.NewPtrAlterConfigsResponse(), nil
				}
				return nil, fmt.Errorf("unexpected admin call %d", request.Key())
			})
			client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			err = client.AlterTopicConfigs(context.Background(), "fixture", []ConfigKV{{Name: "retention.ms", Value: "60000"}})
			if err == nil || !strings.Contains(err.Error(), test.want) || errors.Is(err, ErrUnknownTopicBeforeWrite) != test.unknownTopic || writes.Load() != 0 {
				t.Fatalf("describe refusal: %v, %d writes", err, writes.Load())
			}
		})
	}
}
