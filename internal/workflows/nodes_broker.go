package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/brokers"
	"otto/internal/core"
)

// ParseBrokerPeekRequest preserves the small workflow adapter's fixed request
// rather than accepting the full HTTP consume DTO as a graph parameter.
func ParseBrokerPeekRequest(params json.RawMessage) (string, string, brokers.ConsumeReq, error) {
	fields := bindingFields(params)
	cluster, ok := stringSpec(fields, "cluster_id")
	if !ok {
		return "", "", brokers.ConsumeReq{}, invalid("broker_peek: missing cluster_id")
	}
	topic, ok := stringSpec(fields, "topic")
	if !ok {
		return "", "", brokers.ConsumeReq{}, invalid("broker_peek: missing topic")
	}
	wait := uint64(5000)
	return cluster, topic, brokers.ConsumeReq{Start: brokers.StartPosition{Type: "latest"}, Limit: min(unsignedParam(params, "limit", 20), 50), MaxWaitMS: &wait, Decode: brokers.Auto}, nil
}
func brokerPeekReply(topic string, response brokers.ConsumeResp) (json.RawMessage, []string) {
	type message struct {
		Partition   int32   `json:"partition"`
		Offset      int64   `json:"offset"`
		TimestampMS *int64  `json:"timestamp_ms"`
		Key         *string `json:"key"`
		Value       *string `json:"value"`
	}
	messages := make([]message, 0, len(response.Messages))
	for _, m := range response.Messages {
		row := message{Partition: m.Partition, Offset: m.Offset, TimestampMS: m.TimestampMS}
		if m.Key != nil {
			row.Key = &m.Key.Text
		}
		if m.Value != nil {
			row.Value = &m.Value.Text
		}
		messages = append(messages, row)
	}
	return encodeRaw(struct {
		Topic    string    `json:"topic"`
		Messages []message `json:"messages"`
		Count    int       `json:"count"`
	}{topic, messages, len(messages)}), []string{fmt.Sprintf("broker_peek: %d messages from '%s'", len(messages), topic)}
}
func (s *Service) executeBrokerPeek(ctx context.Context, node Node) (json.RawMessage, []string, error) {
	if s.o.Brokers == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: broker_peek (actual broker service unavailable)")
	}
	cluster, topic, req, e := ParseBrokerPeekRequest(node.Params)
	if e != nil {
		return nil, nil, e
	}
	response, e := s.o.Brokers.Consume(ctx, cluster, topic, req)
	if e != nil {
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "broker_peek: " + e.Error()}
	}
	raw, logs := brokerPeekReply(topic, response)
	return raw, logs, nil
}
