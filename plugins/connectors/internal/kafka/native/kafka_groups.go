package native

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/rustutf8"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kmsg"
	"sort"
	"strings"
	"time"
)

func ParseKafkaMemberAssignment(raw []byte) []TopicPartition {
	out := []TopicPartition{}
	at := 0
	take := func(n int) ([]byte, bool) {
		if n < 0 || n > len(raw)-at {
			return nil, false
		}
		b := raw[at : at+n]
		at += n
		return b, true
	}
	i32 := func() (int32, bool) {
		b, ok := take(4)
		if !ok {
			return 0, false
		}
		return int32(binary.BigEndian.Uint32(b)), true
	}
	if _, ok := take(2); !ok {
		return out
	}
	topics, ok := i32()
	if !ok || topics < 0 {
		return out
	}
	for i := int32(0); i < topics; i++ {
		b, ok := take(2)
		if !ok {
			return out
		}
		n := int16(binary.BigEndian.Uint16(b))
		topic := ""
		if n >= 0 {
			b, ok = take(int(n))
			if !ok {
				return out
			}
			topic = rustutf8.Lossy(b)
		}
		count, ok := i32()
		if !ok {
			return out
		}
		for j := int32(0); j < count; j++ {
			partition, ok := i32()
			if !ok {
				return out
			}
			out = append(out, TopicPartition{Topic: topic, Partition: partition})
		}
	}
	return out
}
func kafkaGroupError(e error) error {
	var code *kerr.Error
	if errors.As(e, &code) && code.Code == 30 {
		return core.Error{Kind: core.Forbidden, Detail: GroupACLDenied}
	}
	return kafkaOperationError(e, "Group list fetch error")
}
func kafkaGroupCodeError(code int16) error {
	if code == 30 {
		return core.Error{Kind: core.Forbidden, Detail: GroupACLDenied}
	}
	return kafkaCodeError(code, "Group list fetch error")
}

func (c *KafkaClient) ListGroups(parent context.Context) ([]GroupSummary, error) {
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return nil, e
	}
	defer done()
	req := kmsg.NewPtrListGroupsRequest()
	out := []GroupSummary{}
	for _, shard := range c.consumer.RequestSharded(ctx, req) {
		if shard.Err != nil {
			return nil, kafkaGroupError(shard.Err)
		}
		r := shard.Resp.(*kmsg.ListGroupsResponse)
		if r.ErrorCode != 0 {
			return nil, kafkaGroupCodeError(r.ErrorCode)
		}
		if len(r.Groups) == 0 {
			continue
		}
		describe := kmsg.NewPtrDescribeGroupsRequest()
		for _, group := range r.Groups {
			describe.Groups = append(describe.Groups, group.Group)
		}
		response, e := describe.RequestWith(ctx, c.consumer.Broker(int(shard.Meta.NodeID)))
		if e != nil {
			return nil, kafkaGroupError(e)
		}
		for _, group := range response.Groups {
			if group.ErrorCode != 0 {
				return nil, kafkaGroupCodeError(group.ErrorCode)
			}
			out = append(out, GroupSummary{GroupID: group.Group, State: group.State, ProtocolType: group.ProtocolType, Members: uint64(len(group.Members))})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GroupID < out[j].GroupID })
	return out, nil
}

func (c *KafkaClient) DescribeGroup(parent context.Context, group string) (GroupDetail, error) {
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return GroupDetail{}, e
	}
	defer done()
	req := kmsg.NewPtrDescribeGroupsRequest()
	req.Groups = []string{group}
	response, e := req.RequestWith(ctx, c.consumer)
	if e != nil {
		return GroupDetail{}, kafkaGroupError(e)
	}
	var info *kmsg.DescribeGroupsResponseGroup
	for i := range response.Groups {
		if response.Groups[i].Group == group {
			info = &response.Groups[i]
			break
		}
	}
	if info == nil {
		return GroupDetail{}, core.Error{Kind: core.NotFound, Detail: "group " + group}
	}
	if info.ErrorCode != 0 {
		return GroupDetail{}, kafkaGroupCodeError(info.ErrorCode)
	}
	out := GroupDetail{GroupID: group, State: info.State, ProtocolType: info.ProtocolType, Protocol: info.Protocol, Members: []GroupMember{}, Offsets: []GroupOffset{}}
	for _, m := range info.Members {
		out.Members = append(out.Members, GroupMember{MemberID: m.MemberID, ClientID: m.ClientID, Host: m.ClientHost, Assignments: ParseKafkaMemberAssignment(m.MemberAssignment)})
	}
	committed, e := c.GroupCommittedOffsets(parent, group, nil)
	if e != nil {
		return GroupDetail{}, e
	}
	targets := []TopicPartition{}
	for key, offset := range committed {
		if offset >= 0 {
			targets = append(targets, key)
		}
	}
	watermarks := c.BatchWatermarks(parent, targets)
	for _, key := range targets {
		value, e := requiredKafkaWatermark(watermarks, key)
		if e != nil {
			return GroupDetail{}, e
		}
		offset := committed[key]
		lag := max(0, value.High-offset)
		out.Offsets = append(out.Offsets, GroupOffset{Topic: key.Topic, Partition: key.Partition, CurrentOffset: offset, HighWatermark: value.High, Lag: lag})
		out.TotalLag += lag
	}
	sort.Slice(out.Offsets, func(i, j int) bool {
		a, b := out.Offsets[i], out.Offsets[j]
		return a.Topic < b.Topic || a.Topic == b.Topic && a.Partition < b.Partition
	})
	return out, nil
}

// LagPartitions supplies the explicit OffsetFetch fallback for older brokers.
func (c *KafkaClient) LagPartitions(ctx context.Context) ([]TopicPartition, error) {
	md, err := c.metadata(ctx, nil)
	if err != nil {
		return nil, err
	}
	c.rememberPartitions(md)
	parts := []TopicPartition{}
	for _, topic := range md.Topics {
		if topic.Topic == nil || IsInternalTopic(*topic.Topic) {
			continue
		}
		for _, partition := range topic.Partitions {
			parts = append(parts, TopicPartition{Topic: *topic.Topic, Partition: partition.Partition})
		}
	}
	return parts, nil
}

// GroupCommittedOffsets first requests the broker's all-offsets form. A nil
// fallback list loads metadata only if the broker rejects that form.
func (c *KafkaClient) GroupCommittedOffsets(ctx context.Context, group string, fallback []TopicPartition) (map[TopicPartition]int64, error) {
	return c.groupCommittedOffsets(ctx, group, func() ([]TopicPartition, error) {
		if fallback != nil {
			return fallback, nil
		}
		return c.LagPartitions(ctx)
	})
}

func (c *KafkaClient) groupCommittedOffsets(
	ctx context.Context,
	group string,
	loadFallback func() ([]TopicPartition, error),
) (map[TopicPartition]int64, error) {
	values, err := c.committedOffsets(ctx, group, nil)
	var problem core.Error
	if err == nil || ctx.Err() != nil || (errors.As(err, &problem) && problem.Kind == core.Forbidden) {
		return values, err
	}
	fallback, err := loadFallback()
	if err != nil {
		return nil, err
	}
	if len(fallback) == 0 {
		return map[TopicPartition]int64{}, nil
	}
	return c.committedOffsets(ctx, group, fallback)
}

func committedOffsetError(code int16) error {
	switch code {
	case 29, 30, 31:
		return core.Error{Kind: core.Forbidden, Detail: GroupACLDenied}
	default:
		return kafkaCodeError(code, "Offset fetch error")
	}
}

func (c *KafkaClient) committedOffsets(parent context.Context, group string, parts []TopicPartition) (map[TopicPartition]int64, error) {
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return nil, e
	}
	defer done()
	req := kmsg.NewPtrOffsetFetchRequest()
	req.Group = group
	modern := kmsg.NewOffsetFetchRequestGroup()
	modern.Group = group
	byTopic := map[string]int{}
	for _, key := range parts {
		i, ok := byTopic[key.Topic]
		if !ok {
			i = len(req.Topics)
			byTopic[key.Topic] = i
			req.Topics = append(req.Topics, kmsg.OffsetFetchRequestTopic{Topic: key.Topic})
			modern.Topics = append(modern.Topics, kmsg.OffsetFetchRequestGroupTopic{Topic: key.Topic})
		}
		req.Topics[i].Partitions = append(req.Topics[i].Partitions, key.Partition)
		modern.Topics[i].Partitions = append(modern.Topics[i].Partitions, key.Partition)
	}
	req.Groups = []kmsg.OffsetFetchRequestGroup{modern}
	response, e := req.RequestWith(ctx, c.consumer)
	if e != nil {
		var code *kerr.Error
		if errors.As(e, &code) {
			return nil, committedOffsetError(code.Code)
		}
		return nil, kafkaOperationError(e, "Offset fetch error")
	}
	// OffsetFetch v0/v1 encode Topics as a non-nullable array. A nil Go slice
	// reaches those brokers as an empty selection, which is not an all-offsets
	// result and must use the explicit partition fallback.
	if parts == nil && response.Version < 2 {
		return nil, kafkaCodeError(35, "Offset fetch error")
	}
	out := map[TopicPartition]int64{}
	if response.Version >= 8 {
		for _, g := range response.Groups {
			if g.Group != group {
				continue
			}
			if g.ErrorCode != 0 {
				return nil, committedOffsetError(g.ErrorCode)
			}
			for _, topic := range g.Topics {
				for _, p := range topic.Partitions {
					if p.ErrorCode == 0 && p.Offset >= 0 && !IsInternalTopic(topic.Topic) {
						out[TopicPartition{Topic: topic.Topic, Partition: p.Partition}] = p.Offset
					}
				}
			}
		}
	} else {
		if response.ErrorCode != 0 {
			return nil, committedOffsetError(response.ErrorCode)
		}
		for _, topic := range response.Topics {
			for _, p := range topic.Partitions {
				if p.ErrorCode == 0 && p.Offset >= 0 && !IsInternalTopic(topic.Topic) {
					out[TopicPartition{Topic: topic.Topic, Partition: p.Partition}] = p.Offset
				}
			}
		}
	}
	return out, nil
}

type ResetFailure struct {
	Error           error
	PartitionErrors []PartitionError
}

func (f *ResetFailure) IntoError() error {
	if len(f.PartitionErrors) == 0 {
		return f.Error
	}
	parts := make([]string, len(f.PartitionErrors))
	for i, p := range f.PartitionErrors {
		parts[i] = fmt.Sprintf("%s[%d]: %s", p.Topic, p.Partition, p.Error)
	}
	return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("%s (partitions not reset: %s; the others were committed)", f.Error, strings.Join(parts, ", "))}
}
func (c *KafkaClient) ResetOffsets(parent context.Context, group string, positions map[TopicPartition]int64) *ResetFailure {
	if len(positions) == 0 {
		return nil
	}
	keys := make([]TopicPartition, 0, len(positions))
	for key, offset := range positions {
		if offset < 0 {
			return &ResetFailure{Error: kafkaCodeError(-186, "Set partition offset error"), PartitionErrors: []PartitionError{}}
		}
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].Topic < keys[j].Topic || keys[i].Topic == keys[j].Topic && keys[i].Partition < keys[j].Partition
	})
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return &ResetFailure{Error: e}
	}
	defer done()
	writer, e := c.adminWriteClient()
	if e != nil {
		return &ResetFailure{Error: e}
	}
	req := kmsg.NewPtrOffsetCommitRequest()
	req.Group = group
	for _, key := range keys {
		if len(req.Topics) == 0 || req.Topics[len(req.Topics)-1].Topic != key.Topic {
			req.Topics = append(req.Topics, kmsg.OffsetCommitRequestTopic{Topic: key.Topic})
		}
		p := kmsg.NewOffsetCommitRequestTopicPartition()
		p.Partition = key.Partition
		p.Offset = positions[key]
		req.Topics[len(req.Topics)-1].Partitions = append(req.Topics[len(req.Topics)-1].Partitions, p)
	}
	response, e := req.RequestWith(ctx, writer)
	if e != nil {
		return &ResetFailure{Error: kafkaOperationError(e, "Consumer commit error"), PartitionErrors: []PartitionError{}}
	}
	failed := map[TopicPartition]int16{}
	var last int16
	for _, topic := range response.Topics {
		for _, p := range topic.Partitions {
			key := TopicPartition{Topic: topic.Topic, Partition: p.Partition}
			if _, ok := positions[key]; ok && p.ErrorCode != 0 {
				failed[key] = p.ErrorCode
				last = p.ErrorCode
			}
		}
	}
	if last == 0 {
		return nil
	}
	failure := &ResetFailure{Error: kafkaCodeError(last, "Consumer commit error"), PartitionErrors: []PartitionError{}}
	for _, key := range keys {
		if code, ok := failed[key]; ok {
			failure.PartitionErrors = append(failure.PartitionErrors, PartitionError{Topic: key.Topic, Partition: key.Partition, Error: fmt.Sprintf("Offset fetch error: %s (%s)", kafkaSourceCodeNames[code], kafkaSourceDescriptions[code])})
		}
	}
	return failure
}

func (c *KafkaClient) ResolveOffset(parent context.Context, topic string, partition int32, mode OffsetResetMode, timestampMS *int64) (int64, error) {
	ctx, done, e := c.operation(parent, 0)
	if e != nil {
		return 0, e
	}
	defer done()
	key := TopicPartition{Topic: topic, Partition: partition}
	watermarkCtx, watermarkDone := context.WithTimeout(ctx, 8*time.Second)
	w, e := c.watermarks(watermarkCtx, key)
	watermarkDone()
	if e != nil {
		return 0, kafkaOperationError(e, "Meta data fetch error")
	}
	switch mode.Mode {
	case "earliest":
		return w.Low, nil
	case "latest":
		return w.High, nil
	case "offset":
		return max(w.Low, min(mode.Offset, w.High)), nil
	case "timestamp":
		ts := int64(0)
		if timestampMS != nil {
			ts = *timestampMS
		}
		if ts < 0 {
			return 0, kafkaCodeError(-186, "Set partition offset error")
		}
		query, queryDone := context.WithTimeout(ctx, 8*time.Second)
		defer queryDone()
		values, e := kafkaOffsetsForClient(query, c.consumer, []TopicPartition{key}, ts, true)
		if e != nil {
			return 0, kafkaOperationError(e, "Offset fetch error")
		}
		if value, ok := values[key]; ok {
			if value == -1 {
				return w.High, nil
			}
			if value >= 0 {
				return value, nil
			}
		}
		return w.Low, nil
	}
	return 0, core.Error{Kind: core.Invalid, Detail: "invalid offset reset mode"}
}

func (c *KafkaClient) ResolveOffsetsBatch(ctx context.Context, parts []TopicPartition, mode OffsetResetMode, timestampMS *int64) (map[TopicPartition]int64, error) {
	result := make(map[TopicPartition]int64, len(parts))
	if len(parts) == 0 {
		return result, nil
	}
	marks := c.BatchWatermarks(ctx, parts)
	for _, part := range parts {
		mark, err := requiredKafkaWatermark(marks, part)
		if err != nil {
			return nil, err
		}
		switch mode.Mode {
		case "earliest", "timestamp":
			result[part] = mark.Low
		case "latest":
			result[part] = mark.High
		case "offset":
			result[part] = max(mark.Low, min(mark.High, mode.Offset))
		default:
			return nil, core.Error{Kind: core.Invalid, Detail: "invalid offset reset mode"}
		}
	}
	if mode.Mode != "timestamp" {
		return result, nil
	}
	ts := int64(0)
	if timestampMS != nil {
		ts = *timestampMS
	}
	if ts < 0 {
		return nil, kafkaCodeError(-186, "Set partition offset error")
	}
	query, done, err := c.operation(ctx, 8*time.Second)
	if err != nil {
		return nil, err
	}
	defer done()
	offsets, err := kafkaOffsetsForClient(query, c.consumer, parts, ts, true)
	if err != nil {
		return nil, kafkaOperationError(err, "Offset fetch error")
	}
	for _, part := range parts {
		if offset, ok := offsets[part]; ok {
			if offset == -1 {
				result[part] = marks[part].High
			} else if offset >= 0 {
				result[part] = offset
			}
		}
	}
	return result, nil
}
