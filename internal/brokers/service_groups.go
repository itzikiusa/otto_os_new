package brokers

import (
	"context"
	"strings"

	"otto/internal/core"
	"otto/internal/orderedjson"
)

func resetBlockedReason(group, state string) *string {
	state = strings.TrimSpace(state)
	// The source uses ASCII-only equality, unlike Unicode case folding.
	asciiLower := func(value string) string {
		b := []byte(value)
		for i, c := range b {
			if c >= 'A' && c <= 'Z' {
				b[i] = c + 32
			}
		}
		return string(b)
	}
	if lower := asciiLower(state); lower == "empty" || lower == "dead" {
		return nil
	}
	if state == "" {
		state = "in an unknown state"
	}
	message := "consumer group " + group + " is " + state + "; stop its consumers first"
	return &message
}
func (s *Service) DescribeGroup(parent context.Context, id, group string) (GroupDetail, error) {
	if err := s.groupBlocked(id); err != nil {
		return GroupDetail{}, err
	}
	var owner *connectionGeneration
	result, err := withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (GroupDetail, error) {
		owner = g
		return g.client.DescribeGroup(ctx, group)
	})
	if owner != nil {
		s.noteGroupResultFor(id, owner, err)
	}
	return result, err
}
func (s *Service) DryRunReset(parent context.Context, id, group string, req GroupResetReq) (DryRunResp, error) {
	if err := s.groupBlocked(id); err != nil {
		return DryRunResp{}, err
	}
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (DryRunResp, error) {
		detail, err := g.client.DescribeGroup(ctx, group)
		if err != nil {
			return DryRunResp{}, err
		}
		out := DryRunResp{Group: group, Warning: resetBlockedReason(group, detail.State), Partitions: []DryRunPartition{}}
		var delta int64
		for _, offset := range detail.Offsets {
			if req.Topic != nil && offset.Topic != *req.Topic {
				continue
			}
			target, err := g.client.ResolveOffset(ctx, offset.Topic, offset.Partition, req.Mode, req.TimestampMS)
			if err != nil {
				return DryRunResp{}, err
			}
			oldLag, newLag := max(offset.HighWatermark-offset.CurrentOffset, 0), max(offset.HighWatermark-target, 0)
			partition := DryRunPartition{Topic: offset.Topic, Partition: offset.Partition, CurrentOffset: offset.CurrentOffset, TargetOffset: target, LagDelta: oldLag - newLag}
			out.Partitions = append(out.Partitions, partition)
			delta += partition.LagDelta
			out.TotalLagBefore += offset.Lag
		}
		out.TotalLagAfter = max(out.TotalLagBefore-delta, 0)
		return out, nil
	})
}
func (s *Service) ResetGroupOffsets(parent context.Context, id, group string, req GroupResetReq, userID string) (GroupDetail, error) {
	if err := s.groupBlocked(id); err != nil {
		return GroupDetail{}, err
	}
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (GroupDetail, error) {
		detail, err := g.client.DescribeGroup(ctx, group)
		if err != nil {
			return GroupDetail{}, err
		}
		if reason := resetBlockedReason(group, detail.State); reason != nil {
			return GroupDetail{}, core.Error{Kind: core.Conflict, Detail: *reason}
		}
		positions := make(map[TopicPartition]int64)
		for _, offset := range detail.Offsets {
			if req.Topic != nil && offset.Topic != *req.Topic {
				continue
			}
			target, err := g.client.ResolveOffset(ctx, offset.Topic, offset.Partition, req.Mode, req.TimestampMS)
			if err != nil {
				return GroupDetail{}, err
			}
			positions[TopicPartition{offset.Topic, offset.Partition}] = target
		}
		failure := g.client.ResetOffsets(ctx, group, positions)
		status := "ok"
		var errorText *string
		partitionErrors := []PartitionError{}
		if failure != nil {
			status = "failed"
			message := failure.Error.Error()
			errorText = &message
			partitionErrors = append(partitionErrors, failure.PartitionErrors...)
		}
		audit := orderedjson.New()
		audit.Set("group", group)
		audit.Set("topic", req.Topic)
		audit.Set("partitions", len(positions))
		audit.Set("outcome", status)
		audit.Set("error", errorText)
		audit.Set("partition_errors", partitionErrors)
		s.AuditWrite(ctx, id, userID, "reset_group_offsets", audit)
		if failure != nil {
			return GroupDetail{}, failure.IntoError()
		}
		return g.client.DescribeGroup(ctx, group)
	})
}

// AuditWrite is the source best-effort append used by matched HTTP writes and
// the reset/replay workflows. It never changes the operation's original result.
func (s *Service) AuditWrite(ctx context.Context, clusterID, userID, operation string, detail any) {
	if s.options.Audit != nil {
		_ = s.options.Audit.Record(ctx, clusterID, userID, operation, detail)
	}
}
