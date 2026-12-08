package native

import (
	"context"
	"errors"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/twmb/franz-go/pkg/kerr"
	"net"
)

const GroupACLDenied = "consumer-group access denied by the broker's ACLs — grant DescribeGroup to view consumer lag and connected consumers"

func kafkaHeadline(code int16) string {
	switch code {
	case -195, -187, -193:
		return "can't reach the brokers — check the bootstrap servers, and that the SSH tunnel for this profile is open"
	case -185, 7:
		return "the brokers didn't answer in time — check the network or tunnel, then retry"
	case -169, 58:
		return "sign-in to the brokers failed — check the profile's SASL user, password and mechanism"
	case 29:
		return "the broker's ACLs deny this principal access to the topic"
	case 31:
		return "the broker's ACLs deny this principal the cluster operation"
	case 44:
		return "the broker's topic policy rejected this change"
	case 37:
		return "invalid partition count for this topic"
	case 38:
		return "invalid replication factor — it can't exceed the number of brokers"
	case 40:
		return "the broker rejected a config value as invalid"
	}
	return ""
}
func kafkaCodeText(code int16) string {
	if headline := kafkaHeadline(code); headline != "" {
		return headline
	}
	if text, ok := kafkaSourceDescriptions[code]; ok {
		return text
	}
	return fmt.Sprintf("Unknown error %d", code)
}
func kafkaCodeError(code int16, operation string) error {
	if headline := kafkaHeadline(code); headline != "" {
		return core.Error{Kind: core.Upstream, Detail: "kafka: " + headline}
	}
	name := kafkaSourceCodeNames[code]
	if name == "" {
		name = "Unknown"
	}
	description := kafkaSourceDescriptions[code]
	if description == "" {
		description = "Unknown broker error"
	}
	return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("kafka: %s: %s (%s)", operation, name, description)}
}
func kafkaOperationError(e error, operation string) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, context.Canceled) {
		return e
	}
	var code *kerr.Error
	if errors.As(e, &code) {
		return kafkaCodeError(code.Code, operation)
	}
	if errors.Is(e, context.DeadlineExceeded) {
		return kafkaCodeError(-185, operation)
	}
	var network net.Error
	if errors.As(e, &network) {
		if network.Timeout() {
			return kafkaCodeError(-185, operation)
		}
		return kafkaCodeError(-195, operation)
	}
	return core.Error{Kind: core.Upstream, Detail: "kafka: " + e.Error()}
}
func topicOperationError(op, name string, code int16) error {
	switch code {
	case 36:
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("topic %s already exists", name)}
	case 3, -188:
		return core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("topic %s not found", name)}
	}
	return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("%s topic %s: %s", op, name, kafkaCodeText(code))}
}
