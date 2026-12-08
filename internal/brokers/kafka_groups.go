package brokers

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kmsg"
	"log/slog"
	"otto/internal/core"
	"otto/internal/rustutf8"
	"sort"
	"strings"
	"sync"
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

// groupCount returns the cluster consumer-group count using only ListGroups
// across coordinator shards, avoiding per-shard DescribeGroups RPC fan-out
// when callers such as Overview only need the count.
func (c *KafkaClient) groupCount(parent context.Context) (uint64, error) {
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return 0, e
	}
	defer done()
	req := kmsg.NewPtrListGroupsRequest()
	var total uint64
	for _, shard := range c.consumer.RequestSharded(ctx, req) {
		if shard.Err != nil {
			return 0, kafkaGroupError(shard.Err)
		}
		r := shard.Resp.(*kmsg.ListGroupsResponse)
		if r.ErrorCode != 0 {
			return 0, kafkaGroupCodeError(r.ErrorCode)
		}
		total += uint64(len(r.Groups))
	}
	return total, nil
}

func (c *KafkaClient) ListGroups(parent context.Context) ([]GroupSummary, error) {
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return nil, e
	}
	defer done()
	req := kmsg.NewPtrListGroupsRequest()
	type describeTask struct {
		nodeID int
		groups []string
	}
	tasks := []describeTask{}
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
		ids := make([]string, 0, len(r.Groups))
		for _, group := range r.Groups {
			ids = append(ids, group.Group)
		}
		tasks = append(tasks, describeTask{nodeID: int(shard.Meta.NodeID), groups: ids})
	}
	out := []GroupSummary{}
	if len(tasks) == 0 {
		return out, nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, min(8, len(tasks)))
	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup
	for _, task := range tasks {
		task := task
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-runCtx.Done():
				return
			}
			defer func() { <-sem }()
			describe := kmsg.NewPtrDescribeGroupsRequest()
			describe.Groups = task.groups
			response, err := describe.RequestWith(runCtx, c.consumer.Broker(task.nodeID))
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = kafkaGroupError(err)
					cancel()
				}
				mu.Unlock()
				return
			}
			local := make([]GroupSummary, 0, len(response.Groups))
			for _, group := range response.Groups {
				if group.ErrorCode != 0 {
					mu.Lock()
					if firstErr == nil {
						firstErr = kafkaGroupCodeError(group.ErrorCode)
						cancel()
					}
					mu.Unlock()
					return
				}
				local = append(local, GroupSummary{GroupID: group.Group, State: group.State, ProtocolType: group.ProtocolType, Members: uint64(len(group.Members))})
			}
			mu.Lock()
			out = append(out, local...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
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
	// Rust kafka.rs:2002-2008 + group_lag.rs (G20): prefer Kafka's broker-native
	// all-committed-offsets OffsetFetch (Topics == nil) first so group detail
	// never multiplies by cluster partitions or misses external-client topics;
	// fall back to cached/fresh metadata + explicit partitions ONLY when the
	// broker does not support NULL-topics requests (v0/v1 or non-ACL protocol error).
	committed, outcome, e := c.listAllCommittedOffsets(ctx, group)
	switch outcome {
	case allOffsetsOK:
		slog.DebugContext(ctx, "kafka offsetfetch outcome", "kafka_offsetfetch_outcome", "null_offsetfetch_ok", "group", group)
	case allOffsetsAuthDenied:
		slog.WarnContext(ctx, "kafka offsetfetch outcome", "kafka_offsetfetch_outcome", "auth_denied", "group", group)
		return GroupDetail{}, e
	case allOffsetsCanceled:
		return GroupDetail{}, e
	default:
		slog.DebugContext(ctx, "kafka offsetfetch outcome", "kafka_offsetfetch_outcome", "legacy_explicit_fallback", "group", group)
	}
	if outcome == allOffsetsFallback {
		parts, warm := c.warmAllNonInternalPartitions()
		if !warm {
			md, epoch, e := c.metadata(ctx, nil)
			if e != nil {
				return GroupDetail{}, e
			}
			c.rememberAllPartitions(epoch, md)
			parts = make([]TopicPartition, 0, len(md.Topics))
			for _, topic := range md.Topics {
				if topic.Topic == nil || IsInternalTopic(*topic.Topic) {
					continue
				}
				for _, p := range topic.Partitions {
					parts = append(parts, TopicPartition{Topic: *topic.Topic, Partition: p.Partition})
				}
			}
		}
		committed, e = c.committedOffsets(ctx, group, parts)
		if e != nil {
			return GroupDetail{}, e
		}
	}
	targets := []TopicPartition{}
	for key, offset := range committed {
		if offset >= 0 {
			targets = append(targets, key)
		}
	}
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		deadline = time.Now().Add(15 * time.Second)
	}
	watermarks := batchWatermarksUntil(ctx, c, targets, deadline)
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
func (c *KafkaClient) committedOffsets(parent context.Context, group string, parts []TopicPartition) (map[TopicPartition]int64, error) {
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return nil, e
	}
	defer done()
	lease, e := c.leaseGroup(group)
	if e != nil {
		return nil, e
	}
	defer lease.Close()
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
	response, e := req.RequestWith(ctx, lease.client)
	if e != nil {
		return nil, kafkaOperationError(e, "Offset fetch error")
	}
	out := map[TopicPartition]int64{}
	if response.Version >= 8 {
		for _, g := range response.Groups {
			if g.Group != group {
				continue
			}
			if g.ErrorCode != 0 {
				return nil, kafkaCodeError(g.ErrorCode, "Offset fetch error")
			}
			for _, topic := range g.Topics {
				for _, p := range topic.Partitions {
					if p.ErrorCode != 0 {
						if isKafkaAuthErrorCode(p.ErrorCode) {
							return nil, kafkaAuthProbeError(p.ErrorCode)
						}
						continue
					}
					out[TopicPartition{Topic: topic.Topic, Partition: p.Partition}] = p.Offset
				}
			}
		}
	} else {
		if response.ErrorCode != 0 {
			return nil, kafkaCodeError(response.ErrorCode, "Offset fetch error")
		}
		for _, topic := range response.Topics {
			for _, p := range topic.Partitions {
				if p.ErrorCode != 0 {
					if isKafkaAuthErrorCode(p.ErrorCode) {
						return nil, kafkaAuthProbeError(p.ErrorCode)
					}
					continue
				}
				out[TopicPartition{Topic: topic.Topic, Partition: p.Partition}] = p.Offset
			}
		}
	}
	return out, nil
}

type allOffsetsProbe uint8

const (
	allOffsetsOK allOffsetsProbe = iota
	allOffsetsAuthDenied
	allOffsetsCanceled
	allOffsetsFallback
)

// isKafkaAuthErrorCode matches Rust group_lag.rs:62-69 (TOPIC 29, GROUP 30, CLUSTER 31).
func isKafkaAuthErrorCode(code int16) bool {
	return code == 29 || code == 30 || code == 31
}

func kafkaAuthProbeError(code int16) error {
	if code == 30 {
		return core.Error{Kind: core.Forbidden, Detail: GroupACLDenied}
	}
	return core.Error{Kind: core.Forbidden, Detail: fmt.Sprintf("Kafka group authorization failed (%s)", kafkaCodeText(code))}
}

// listAllCommittedOffsets queries all committed non-internal offsets for group
// using Kafka's OffsetFetch all-partitions encoding (req.Topics == nil for v2..v7
// and modern.Topics == nil for v8+), matching Rust group_lag.rs::list_all_committed_offsets.
func (c *KafkaClient) listAllCommittedOffsets(parent context.Context, group string) (map[TopicPartition]int64, allOffsetsProbe, error) {
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return nil, allOffsetsFallback, e
	}
	defer done()
	lease, e := c.leaseGroup(group)
	if e != nil {
		return nil, allOffsetsFallback, e
	}
	defer lease.Close()
	req := kmsg.NewPtrOffsetFetchRequest()
	req.Group = group
	req.Topics = nil
	modern := kmsg.NewOffsetFetchRequestGroup()
	modern.Group = group
	modern.Topics = nil
	req.Groups = []kmsg.OffsetFetchRequestGroup{modern}
	response, e := req.RequestWith(ctx, lease.client)
	if e != nil {
		var ke *kerr.Error
		if errors.As(e, &ke) && isKafkaAuthErrorCode(ke.Code) {
			return nil, allOffsetsAuthDenied, kafkaAuthProbeError(ke.Code)
		}
		if ctx.Err() != nil || errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
			return nil, allOffsetsCanceled, kafkaOperationError(e, "Offset fetch error")
		}
		return nil, allOffsetsFallback, nil
	}
	if response.Version < 2 {
		return nil, allOffsetsFallback, nil
	}
	out := map[TopicPartition]int64{}
	if response.Version >= 8 {
		for _, g := range response.Groups {
			if g.Group != group {
				continue
			}
			if g.ErrorCode != 0 {
				if isKafkaAuthErrorCode(g.ErrorCode) {
					return nil, allOffsetsAuthDenied, kafkaAuthProbeError(g.ErrorCode)
				}
				return nil, allOffsetsFallback, nil
			}
			for _, topic := range g.Topics {
				if IsInternalTopic(topic.Topic) {
					continue
				}
				for _, p := range topic.Partitions {
					if p.ErrorCode != 0 || p.Offset < 0 {
						continue
					}
					out[TopicPartition{Topic: topic.Topic, Partition: p.Partition}] = p.Offset
				}
			}
		}
		return out, allOffsetsOK, nil
	}
	if response.ErrorCode != 0 {
		if isKafkaAuthErrorCode(response.ErrorCode) {
			return nil, allOffsetsAuthDenied, kafkaAuthProbeError(response.ErrorCode)
		}
		return nil, allOffsetsFallback, nil
	}
	for _, topic := range response.Topics {
		if IsInternalTopic(topic.Topic) {
			continue
		}
		for _, p := range topic.Partitions {
			if p.ErrorCode != 0 || p.Offset < 0 {
				continue
			}
			out[TopicPartition{Topic: topic.Topic, Partition: p.Partition}] = p.Offset
		}
	}
	return out, allOffsetsOK, nil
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
	lease, e := c.leaseGroup(group)
	if e != nil {
		return &ResetFailure{Error: e}
	}
	defer lease.Close()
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
	response, e := req.RequestWith(ctx, lease.client)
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
