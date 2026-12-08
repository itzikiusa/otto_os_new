package brokers

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/core"
)

func groupExactOffsets(exact []PartitionStart) map[int32][]int64 {
	grouped := make(map[int32][]int64)
	for _, target := range exact {
		if target.Partition < 0 || target.Offset < 0 {
			continue
		}
		grouped[target.Partition] = append(grouped[target.Partition], target.Offset)
	}
	for p, offsets := range grouped {
		sort.Slice(offsets, func(i, j int) bool { return offsets[i] < offsets[j] })
		unique := offsets[:0]
		for _, off := range offsets {
			if len(unique) == 0 || unique[len(unique)-1] != off {
				unique = append(unique, off)
			}
		}
		grouped[p] = unique
	}
	return grouped
}

func (c *KafkaClient) ConsumeRawExact(parent context.Context, topic string, req ConsumeReq, exact []PartitionStart, byteBudget *uint64) (RawConsume, error) {
	out := RawConsume{Messages: []RawMessage{}, Partitions: []PartitionRange{}}
	if len(exact) == 0 {
		return out, nil
	}
	ctx, finish, e := c.operation(parent, 0)
	if e != nil {
		return RawConsume{}, e
	}
	defer finish()
	targets, e := c.partitionTargets(ctx, []string{topic})
	if e != nil {
		return RawConsume{}, e
	}
	if len(targets) == 0 {
		return RawConsume{}, core.Error{Kind: core.NotFound, Detail: "topic " + topic}
	}
	grouped := groupExactOffsets(exact)
	parts := make([]int32, 0, len(grouped))
	for _, key := range targets {
		if _, ok := grouped[key.Partition]; ok {
			parts = append(parts, key.Partition)
		}
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i] < parts[j] })
	if len(parts) == 0 {
		return out, nil
	}
	limit := int64(min(max(req.Limit, 1), 5000))
	lease, e := c.leasePeek()
	if e != nil {
		return out, e
	}
	defer lease.Close()
	tpTargets := make([]TopicPartition, len(parts))
	for i, p := range parts {
		tpTargets[i] = TopicPartition{Topic: topic, Partition: p}
	}
	watermarks := c.BatchWatermarks(ctx, tpTargets)
	wanted := make(map[int32][]int64, len(parts))
	idx := make(map[int32]int, len(parts))
	cursor := make(map[int32]int64, len(parts))
	doneParts := make(map[int32]bool, len(parts))
	var totalWanted int64
	for _, p := range parts {
		w, ok := watermarks[TopicPartition{Topic: topic, Partition: p}]
		if !ok {
			return out, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("could not read offsets for %s partition %d; retry after the broker recovers", topic, p)}
		}
		out.Partitions = append(out.Partitions, PartitionRange{Partition: p, Low: w.Low, High: w.High})
		inRange := make([]int64, 0, len(grouped[p]))
		for _, off := range grouped[p] {
			if off >= w.Low && off < w.High {
				inRange = append(inRange, off)
			}
		}
		if len(inRange) == 0 {
			doneParts[p] = true
			continue
		}
		wanted[p] = inRange
		idx[p] = 0
		cursor[p] = inRange[0]
		totalWanted += int64(len(inRange))
	}
	if totalWanted == 0 {
		return out, nil
	}
	metadataReq := kmsg.NewPtrMetadataRequest()
	metadataReq.Topics = []kmsg.MetadataRequestTopic{{Topic: &topic}}
	md, e := lease.client.RequestCachedMetadata(ctx, metadataReq, 5*time.Minute)
	if e != nil {
		return out, kafkaOperationError(e, "Meta data fetch error")
	}
	locations := map[int32]kafkaFetchPart{}
	rememberFetchLocations(locations, topic, md)
	want := min(limit, totalWanted)
	waitMS := uint64(5000)
	if req.MaxWaitMS != nil {
		waitMS = *req.MaxWaitMS
	}
	began := time.Now()
	var bytes uint64
	overBudget := false
	waveCtx, cancelWave := context.WithCancel(ctx)
	var pending sync.WaitGroup
	defer func() { cancelWave(); pending.Wait() }()
	retryAfter := map[int32]time.Time{}
	launch := func() <-chan kafkaFetchEvent {
		fetch := make([]kafkaFetchPart, 0, len(parts))
		for _, p := range parts {
			if doneParts[p] || time.Now().Before(retryAfter[p]) {
				continue
			}
			if location, ok := locations[p]; ok {
				location.offset = cursor[p]
				fetch = append(fetch, location)
			}
		}
		if len(fetch) == 0 {
			return nil
		}
		return kafkaFetchWave(waveCtx, lease.client, topic, fetch, &pending)
	}
	events := launch()
consume:
	for int64(len(out.Messages)) < want && uint64(time.Since(began)/time.Millisecond) < waitMS && len(doneParts) < len(parts) {
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return out, ctx.Err()
		case <-timer.C:
			if events == nil {
				events = launch()
			}
			continue
		case event, ok := <-events:
			timer.Stop()
			if !ok {
				if uint64(time.Since(began)/time.Millisecond) >= waitMS {
					break consume
				}
				events = launch()
				continue
			}
			if event.failed {
				retryAfter[event.partition] = time.Now().Add(500 * time.Millisecond)
				recovery, done := context.WithDeadline(ctx, began.Add(time.Duration(min(waitMS, uint64((1<<63-1)/int64(time.Millisecond))))*time.Millisecond))
				if event.errorCode == 1 {
					earliest, err := kafkaOffsetsForClient(recovery, lease.client, []TopicPartition{{Topic: topic, Partition: event.partition}}, -2, false)
					if err == nil {
						if low, ok := earliest[TopicPartition{Topic: topic, Partition: event.partition}]; ok {
							list := wanted[event.partition]
							i := idx[event.partition]
							for i < len(list) && list[i] < low {
								i++
							}
							idx[event.partition] = i
							if i >= len(list) {
								doneParts[event.partition] = true
							} else {
								cursor[event.partition] = list[i]
							}
						}
					}
				} else if sourceFetchNeedsMetadata(event.errorCode) {
					if raw, err := lease.client.Request(recovery, metadataReq); err == nil {
						rememberFetchLocations(locations, topic, raw.(*kmsg.MetadataResponse))
					}
				}
				done()
				continue
			}
			if event.end {
				list := wanted[event.partition]
				i := idx[event.partition]
				for i < len(list) && list[i] < event.next {
					i++
				}
				idx[event.partition] = i
				if i >= len(list) || event.next >= watermarks[TopicPartition{Topic: topic, Partition: event.partition}].High {
					doneParts[event.partition] = true
				} else {
					cursor[event.partition] = max(event.next, list[i])
				}
				continue
			}
			record := event.record
			if record == nil || record.Topic != topic || doneParts[record.Partition] {
				continue
			}
			list := wanted[record.Partition]
			i := idx[record.Partition]
			for i < len(list) && list[i] < record.Offset {
				i++
			}
			idx[record.Partition] = i
			if i >= len(list) {
				doneParts[record.Partition] = true
				continue
			}
			if record.Offset != list[i] {
				continue
			}
			size := uint64(len(record.Key)) + uint64(len(record.Value))
			for _, header := range record.Headers {
				size += uint64(len(header.Key)) + uint64(len(header.Value))
			}
			if byteBudget != nil && (bytes > *byteBudget || size > *byteBudget-bytes) {
				overBudget = true
				break consume
			}
			message := RawMessage{Partition: record.Partition, Offset: record.Offset, Key: ownedKafkaBytes(record.Key), Value: ownedKafkaBytes(record.Value), Headers: make([]RawHeader, len(record.Headers)), Size: size}
			for hi, h := range record.Headers {
				message.Headers[hi] = RawHeader{Key: h.Key, Value: ownedKafkaBytes(h.Value)}
			}
			if record.Attrs.TimestampType() >= 0 {
				ms := record.Timestamp.UnixMilli()
				if ms != -1 {
					message.TimestampMS = &ms
				}
			}
			out.Messages = append(out.Messages, message)
			bytes += size
			i++
			idx[record.Partition] = i
			if i >= len(list) {
				doneParts[record.Partition] = true
			}
		}
	}
	out.Incomplete = overBudget || (int64(len(out.Messages)) < want && len(doneParts) < len(parts))
	out.Truncated = out.Incomplete || (int64(len(out.Messages)) < totalWanted && int64(len(out.Messages)) >= want)
	sort.SliceStable(out.Messages, func(i, j int) bool {
		a, b := out.Messages[i], out.Messages[j]
		return a.Partition < b.Partition || a.Partition == b.Partition && a.Offset < b.Offset
	})
	return out, nil
}
