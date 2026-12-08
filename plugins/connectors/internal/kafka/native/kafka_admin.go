package native

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kmsg"
)

// ErrUnknownTopicBeforeWrite is emitted only by the exact topic's
// DescribeConfigs response, before any AlterConfigs is sent.
var ErrUnknownTopicBeforeWrite = errors.New("the broker could not describe this topic before editing its config")

func (c *KafkaClient) WarmTopicAdmin(parent context.Context) error {
	ctx, done, err := c.operation(parent, 2*time.Second)
	if err != nil {
		return err
	}
	defer done()
	c.mu.Lock()
	if c.closed || c.adminWriter != nil {
		c.mu.Unlock()
		return nil
	}
	// Prepare a candidate without making a real mutation wait for the hint.
	// A writer opened by a concurrent mutation takes precedence.
	writer, err := c.newClient("admin_writer")
	c.mu.Unlock()
	if err != nil {
		return err
	}
	metadata := kmsg.NewPtrMetadataRequest()
	metadata.Topics = []kmsg.MetadataRequestTopic{}
	response, err := metadata.RequestWith(ctx, writer)
	if err == nil {
		if response.ControllerID < 0 {
			err = errors.New("Kafka metadata did not identify a controller")
		} else {
			_, err = writer.Broker(int(response.ControllerID)).Request(ctx, metadata)
		}
	}
	c.mu.Lock()
	keep := err == nil && ctx.Err() == nil && !c.closed && c.adminWriter == nil
	closeCandidate := !c.closed && !keep
	if keep {
		c.adminWriter = writer
	} else if closeCandidate {
		delete(c.clients, writer)
	}
	c.mu.Unlock()
	if closeCandidate {
		writer.Close()
	}
	return err
}

func (c *KafkaClient) CreateTopic(parent context.Context, r CreateTopicReq) error {
	ctx, done, e := c.operation(parent, 20*time.Second)
	if e != nil {
		return e
	}
	defer done()
	client, e := c.adminWriteClient()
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
	client, e := c.adminWriteClient()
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
func mergedTopicOverrides(topic string, current []kmsg.DescribeConfigsResponseResource, edits []ConfigKV) (map[string]string, error) {
	merged := make(map[string]string, len(edits))
	for _, edit := range edits {
		merged[edit.Name] = edit.Value
	}
	described := false
	for _, resource := range current {
		if resource.ResourceType != 2 || resource.ResourceName != topic {
			continue
		}
		if len(current) == 1 && resource.ErrorCode == kerr.UnknownTopicOrPartition.Code {
			return nil, ErrUnknownTopicBeforeWrite
		}
		if resource.ErrorCode != 0 {
			return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("could not read the current config of %s (%s); nothing was changed", topic, kafkaCodeText(resource.ErrorCode))}
		}
		described = true
		for _, entry := range resource.Configs {
			if entry.Source != kmsg.ConfigSourceDynamicTopicConfig {
				continue
			}
			if _, edited := merged[entry.Name]; edited {
				continue
			}
			if entry.Value == nil {
				return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("%s has a sensitive override `%s` whose value the broker does not return; changing another key would reset it, so nothing was changed", topic, entry.Name)}
			}
			merged[entry.Name] = *entry.Value
		}
	}
	if !described {
		return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("the broker returned no config for %s; nothing was changed", topic)}
	}
	return merged, nil
}

func (c *KafkaClient) AlterTopicConfigs(parent context.Context, topic string, kvs []ConfigKV) error {
	response, e := c.describeConfigs(parent, []string{topic})
	if e != nil {
		return e
	}
	merged, e := mergedTopicOverrides(topic, response.Resources, kvs)
	if e != nil {
		return e
	}
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return e
	}
	defer done()
	client, e := c.adminWriteClient()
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
