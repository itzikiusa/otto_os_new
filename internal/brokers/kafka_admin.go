package brokers

import (
	"context"
	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/core"
	"sort"
	"strings"
	"time"
)

func (c *KafkaClient) CreateTopic(parent context.Context, r CreateTopicReq) error {
	ctx, done, e := c.operation(parent, 20*time.Second)
	if e != nil {
		return e
	}
	defer done()
	client, e := c.adminClient()
	if e != nil {
		return e
	}
	if strings.ContainsRune(r.Name, 0) {
		return core.Error{Kind: core.Upstream, Detail: "kafka: FFI nul error"}
	}
	if r.Partitions > 100000 {
		return core.Error{Kind: core.Upstream, Detail: "kafka: Admin operation creation error: num_partitions out of expected range 1..100000 or -1 for broker default"}
	}
	if r.ReplicationFactor > 10000 {
		return core.Error{Kind: core.Upstream, Detail: "kafka: Admin operation creation error: replication_factor out of expected range -1..10000"}
	}
	req := kmsg.NewPtrCreateTopicsRequest()
	req.TimeoutMillis = 20000
	topic := kmsg.CreateTopicsRequestTopic{Topic: r.Name, NumPartitions: max(1, r.Partitions), ReplicationFactor: int16(max(1, r.ReplicationFactor))}
	values := map[string]string{}
	for _, kv := range r.Configs {
		values[kv.Name] = kv.Value
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		v := values[key]
		topic.Configs = append(topic.Configs, kmsg.CreateTopicsRequestTopicConfig{Name: key, Value: &v})
	}
	req.Topics = []kmsg.CreateTopicsRequestTopic{topic}
	response, e := req.RequestWith(ctx, client)
	c.forgetPartitions(r.Name)
	if e != nil {
		return kafkaOperationError(e, "Admin operation error")
	}
	for _, topic := range response.Topics {
		if topic.ErrorCode != 0 {
			return topicOperationError("create", topic.Topic, topic.ErrorCode)
		}
	}
	return nil
}
func (c *KafkaClient) DeleteTopic(parent context.Context, topic string) error {
	ctx, done, e := c.operation(parent, 20*time.Second)
	if e != nil {
		return e
	}
	defer done()
	client, e := c.adminClient()
	if e != nil {
		return e
	}
	req := kmsg.NewPtrDeleteTopicsRequest()
	req.TimeoutMillis = 20000
	req.TopicNames = []string{topic}
	req.Topics = []kmsg.DeleteTopicsRequestTopic{{Topic: &topic}}
	response, e := req.RequestWith(ctx, client)
	c.forgetPartitions(topic)
	if e != nil {
		return kafkaOperationError(e, "Admin operation error")
	}
	for _, r := range response.Topics {
		if r.ErrorCode != 0 {
			name := topic
			if r.Topic != nil {
				name = *r.Topic
			}
			return topicOperationError("delete", name, r.ErrorCode)
		}
	}
	return nil
}

func configSourceName(s kmsg.ConfigSource) string {
	switch int8(s) {
	case 1:
		return "DynamicTopic"
	case 2:
		return "DynamicBroker"
	case 3:
		return "DynamicDefaultBroker"
	case 4:
		return "StaticBroker"
	case 5:
		return "Default"
	}
	return "Unknown"
}
func (c *KafkaClient) describeConfigs(parent context.Context, topics []string) (*kmsg.DescribeConfigsResponse, error) {
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return nil, e
	}
	defer done()
	client, e := c.adminClient()
	if e != nil {
		return nil, e
	}
	req := kmsg.NewPtrDescribeConfigsRequest()
	for _, name := range topics {
		req.Resources = append(req.Resources, kmsg.DescribeConfigsRequestResource{ResourceType: 2, ResourceName: name})
	}
	response, e := req.RequestWith(ctx, client)
	if e != nil {
		return nil, kafkaOperationError(e, "Admin operation error")
	}
	return response, nil
}
func (c *KafkaClient) TopicConfigs(ctx context.Context, topic string) ([]TopicConfigEntry, error) {
	response, e := c.describeConfigs(ctx, []string{topic})
	if e != nil {
		return nil, e
	}
	out := []TopicConfigEntry{}
	for _, r := range response.Resources {
		if r.ErrorCode != 0 {
			return nil, core.Error{Kind: core.Upstream, Detail: "describe configs: " + kafkaCodeText(r.ErrorCode)}
		}
		for _, entry := range r.Configs {
			out = append(out, TopicConfigEntry{Name: entry.Name, Value: entry.Value, Source: configSourceName(entry.Source), IsDefault: entry.IsDefault || entry.Source == 5, IsSensitive: entry.IsSensitive, IsReadOnly: entry.ReadOnly})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
func (c *KafkaClient) TopicsCleanupPolicy(ctx context.Context, topics []string) map[string]*string {
	out := map[string]*string{}
	if len(topics) == 0 {
		return out
	}
	response, e := c.describeConfigs(ctx, topics)
	if e != nil {
		return out
	}
	for _, r := range response.Resources {
		if r.ErrorCode != 0 || r.ResourceType != 2 {
			continue
		}
		var policy *string
		for _, entry := range r.Configs {
			if entry.Name == "cleanup.policy" {
				policy = entry.Value
				break
			}
		}
		out[r.ResourceName] = policy
	}
	return out
}
func (c *KafkaClient) AlterTopicConfigs(parent context.Context, topic string, kvs []ConfigKV) error {
	response, e := c.describeConfigs(parent, []string{topic})
	if e != nil {
		return e
	}
	merged := map[string]string{}
	for _, r := range response.Resources {
		if r.ErrorCode != 0 {
			continue
		}
		for _, entry := range r.Configs {
			if entry.Source == 1 && entry.Value != nil {
				merged[entry.Name] = *entry.Value
			}
		}
	}
	for _, kv := range kvs {
		merged[kv.Name] = kv.Value
	}
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return e
	}
	defer done()
	client, e := c.adminClient()
	if e != nil {
		return e
	}
	req := kmsg.NewPtrAlterConfigsRequest()
	resource := kmsg.AlterConfigsRequestResource{ResourceType: 2, ResourceName: topic}
	keys := make([]string, 0, len(merged))
	for key := range merged {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := merged[key]
		resource.Configs = append(resource.Configs, kmsg.AlterConfigsRequestResourceConfig{Name: key, Value: &value})
	}
	req.Resources = []kmsg.AlterConfigsRequestResource{resource}
	result, e := req.RequestWith(ctx, client)
	if e != nil {
		return kafkaOperationError(e, "Admin operation error")
	}
	for _, r := range result.Resources {
		if r.ErrorCode != 0 {
			return core.Error{Kind: core.Upstream, Detail: "alter config: " + kafkaCodeText(r.ErrorCode)}
		}
	}
	return nil
}
