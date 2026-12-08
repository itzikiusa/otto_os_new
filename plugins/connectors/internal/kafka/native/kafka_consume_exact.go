package native

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/twmb/franz-go/pkg/kmsg"
)

const maxExactTargets = 5000

// ConsumeExact reads only the requested offsets using the isolated peek
// connection. The returned records retain the caller's first-occurrence order.
func (c *KafkaClient) ConsumeExact(parent context.Context, topic string, targets []PartitionStart) (RawConsume, error) {
	result := RawConsume{Messages: []RawMessage{}, Partitions: []PartitionRange{}}
	if len(targets) == 0 {
		return result, nil
	}
	targets = targets[:min(len(targets), maxExactTargets)]
	ctx, finish, err := c.operation(parent, 0)
	if err != nil {
		return result, err
	}
	defer finish()

	outstanding := make(map[int32][]int64)
	for _, target := range targets {
		outstanding[target.Partition] = append(outstanding[target.Partition], target.Offset)
	}
	parts := make([]TopicPartition, 0, len(outstanding))
	for part := range outstanding {
		parts = append(parts, TopicPartition{Topic: topic, Partition: part})
	}
	slices.SortFunc(parts, func(a, b TopicPartition) int {
		return cmp.Compare(a.Partition, b.Partition)
	})

	lease, err := c.leasePeek()
	if err != nil {
		return result, err
	}
	defer lease.Close()
	watermarks := c.BatchWatermarks(ctx, parts)
	for _, part := range parts {
		mark, ok := watermarks[part]
		if !ok {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			return result, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf(
				"could not read offsets for %s partition %d; retry after the broker recovers", topic, part.Partition,
			)}
		}
		result.Partitions = append(result.Partitions, PartitionRange{Partition: part.Partition, Low: mark.Low, High: mark.High})
		offsets := outstanding[part.Partition]
		slices.Sort(offsets)
		offsets = slices.Compact(offsets)
		offsets = slices.DeleteFunc(offsets, func(offset int64) bool {
			return offset < mark.Low || offset >= mark.High
		})
		if len(offsets) == 0 {
			delete(outstanding, part.Partition)
		} else {
			outstanding[part.Partition] = offsets
		}
	}
	if len(outstanding) == 0 {
		return result, nil
	}

	metadata := kmsg.NewPtrMetadataRequest()
	metadata.Topics = []kmsg.MetadataRequestTopic{{Topic: &topic}}
	reply, err := lease.client.RequestCachedMetadata(ctx, metadata, 5*time.Minute)
	if err != nil {
		return result, kafkaOperationError(err, "Meta data fetch error")
	}
	locations := map[int32]kafkaFetchPart{}
	rememberFetchLocations(locations, topic, reply)
	fetchCtx, stopFetch := context.WithTimeout(ctx, 10*time.Second)
	var fetches sync.WaitGroup
	defer func() { stopFetch(); fetches.Wait() }()

	found := make(map[PartitionStart]RawMessage)
	var usedBytes uint64
	var overBudget bool
	for len(outstanding) != 0 && fetchCtx.Err() == nil && !overBudget {
		fetch := make([]kafkaFetchPart, 0, len(outstanding))
		for _, part := range parts {
			requested := outstanding[part.Partition]
			location, available := locations[part.Partition]
			if available && len(requested) != 0 {
				location.offset = requested[0]
				fetch = append(fetch, location)
			}
		}
		moved := false
		refresh := len(fetch) < len(outstanding)
		skipUntil := make(map[int32]int64)
		if len(fetch) != 0 {
			events := kafkaFetchWave(fetchCtx, lease.client, topic, fetch, &fetches)
			for event := range events {
				requested := outstanding[event.partition]
				if len(requested) == 0 {
					continue
				}
				if event.failed {
					refresh = refresh || sourceFetchNeedsMetadata(event.errorCode)
					continue
				}
				if event.end {
					// Compacting a range can advance the fetch cursor without
					// delivering a record for every requested offset.
					for len(requested) != 0 && requested[0] < event.next {
						requested = requested[1:]
						moved = true
					}
				} else if record := event.record; record != nil && record.Topic == topic {
					if seek, ok := skipUntil[event.partition]; ok && record.Offset < seek {
						continue
					}
					result.Scanned++
					for len(requested) != 0 && requested[0] < record.Offset {
						requested = requested[1:]
						moved = true
					}
					if len(requested) != 0 && requested[0] == record.Offset {
						size := kafkaRawSize(record)
						if size > MaxConsumeBytes-usedBytes {
							overBudget = true
							stopFetch()
							break
						}
						found[PartitionStart{Partition: record.Partition, Offset: record.Offset}] = kafkaRawMessage(record, size)
						usedBytes += size
						requested = requested[1:]
						moved = true
					}
					if len(requested) != 0 && requested[0]-record.Offset > 128 {
						skipUntil[event.partition] = requested[0]
					}
				}
				if len(requested) == 0 {
					delete(outstanding, event.partition)
					if len(outstanding) == 0 {
						stopFetch()
						break
					}
				} else {
					outstanding[event.partition] = requested
				}
			}
		}
		if refresh && fetchCtx.Err() == nil {
			if raw, err := lease.client.Request(fetchCtx, metadata); err == nil {
				rememberFetchLocations(locations, topic, raw.(*kmsg.MetadataResponse))
			}
		}
		if !moved && len(outstanding) != 0 && fetchCtx.Err() == nil {
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-timer.C:
			case <-fetchCtx.Done():
				timer.Stop()
			}
		}
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}

	for _, target := range targets {
		if record, ok := found[target]; ok {
			result.Messages = append(result.Messages, record)
			delete(found, target)
		}
	}
	result.Truncated = overBudget
	result.Incomplete = overBudget || len(outstanding) != 0
	return result, nil
}
