package native

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
)

// Match the host's lag-alert limits. The caller has already selected the
// enabled, sorted, unique groups from the authorized saved cluster.
const (
	kafkaLagAlertMaxGroups = 20
	kafkaLagAlertTimeout   = 15 * time.Second
)

// EvaluateLagAlerts reads committed offsets and one union of their watermarks.
// It returns current lag per group and topic without editing alert records.
func (c *KafkaClient) EvaluateLagAlerts(parent context.Context, groups []string) (map[string]int64, error) {
	if len(groups) > kafkaLagAlertMaxGroups {
		return nil, core.Error{Kind: core.Invalid, Detail: "Kafka lag alert evaluation is limited to 20 groups"}
	}
	lags := make(map[string]int64)
	if len(groups) == 0 {
		return lags, nil
	}
	ctx, done, err := c.operation(parent, kafkaLagAlertTimeout)
	if err != nil {
		return nil, err
	}
	defer done()

	var partitionSnapshot []TopicPartition
	loadFallback := func() ([]TopicPartition, error) {
		if partitionSnapshot != nil {
			return partitionSnapshot, nil
		}
		parts, err := c.LagPartitions(ctx)
		if err == nil {
			partitionSnapshot = parts
		}
		return parts, err
	}

	offsetsByGroup := make(map[string]map[TopicPartition]int64, len(groups))
	uniquePartitions := make(map[TopicPartition]struct{})
	for _, group := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		offsets, err := c.groupCommittedOffsets(ctx, group, loadFallback)
		var problem core.Error
		if errors.As(err, &problem) && problem.Kind == core.Forbidden {
			break
		}
		if err != nil || len(offsets) == 0 {
			continue
		}
		offsetsByGroup[group] = offsets
		for partition := range offsets {
			uniquePartitions[partition] = struct{}{}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(uniquePartitions) == 0 {
		return lags, nil
	}

	partitions := make([]TopicPartition, 0, len(uniquePartitions))
	for partition := range uniquePartitions {
		partitions = append(partitions, partition)
	}
	slices.SortFunc(partitions, func(a, b TopicPartition) int {
		if order := cmp.Compare(a.Topic, b.Topic); order != 0 {
			return order
		}
		return cmp.Compare(a.Partition, b.Partition)
	})
	watermarks := c.BatchWatermarks(ctx, partitions)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for group, offsets := range offsetsByGroup {
		for partition, offset := range offsets {
			if mark, ok := watermarks[partition]; ok {
				lags[group+":"+partition.Topic] += max(0, mark.High-offset)
			}
		}
	}
	return lags, nil
}
