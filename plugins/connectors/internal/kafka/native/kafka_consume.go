package native

import (
	"context"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/rustutf8"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"sort"
	"strings"
	"sync"
	"time"
)

const MaxConsumeBytes uint64 = 16 * 1024 * 1024

type RawMessage struct {
	Partition   int32       `json:"partition"`
	Offset      int64       `json:"offset"`
	TimestampMS *int64      `json:"timestamp_ms"`
	Key         []byte      `json:"key"`
	Value       []byte      `json:"value"`
	Headers     []RawHeader `json:"headers"`
	Size        uint64      `json:"size"`
}
type RawConsume struct {
	Messages    []RawMessage     `json:"messages"`
	Partitions  []PartitionRange `json:"partitions"`
	Truncated   bool             `json:"truncated"`
	Incomplete  bool             `json:"incomplete"`
	Scanned     int64            `json:"scanned"`
	ScanCapped  bool             `json:"scan_capped"`
	NextOffsets []PartitionStart `json:"next_offsets"`
}

type PartitionStart struct {
	Partition int32 `json:"partition"`
	Offset    int64 `json:"offset"`
}
type kafkaAvailable struct {
	partition int32
	available int64
}

func latestKafkaSplit(parts []kafkaAvailable, n int64) map[int32]int64 {
	order := append([]kafkaAvailable{}, parts...)
	sort.SliceStable(order, func(i, j int) bool { return order[i].available < order[j].available })
	remaining := max(n, 0)
	out := map[int32]int64{}
	for i, part := range order {
		left := int64(len(order) - i)
		take := max(0, min(part.available, (remaining+left-1)/left))
		remaining -= take
		out[part.partition] = take
	}
	return out
}

type kafkaFetchEvent struct {
	record    *kgo.Record
	partition int32
	next      int64
	end       bool
	failed    bool
	errorCode int16
}

// Source librdkafka fetcher.c caps Fetch16 and falls back12 without topic IDs.
type kafkaLimitedFetch struct {
	*kmsg.FetchRequest
	maximum int16
}

func (r *kafkaLimitedFetch) MaxVersion() int16 { return r.maximum }

type kafkaFetchPart struct {
	id, leader, epoch int32
	topicID           [16]byte
	offset            int64
}

// Use the upstream public decoder rather than PollRecords: its returned next
// offset retains compacted/empty batch progress, which source PartitionEOF
// needs. No additional record, legacy-message, CRC or compression parser.
func kafkaFetchWave(ctx context.Context, client *kgo.Client, topic string, parts []kafkaFetchPart, owned *sync.WaitGroup) <-chan kafkaFetchEvent {
	events := make(chan kafkaFetchEvent, 1)
	owned.Add(1)
	go func() {
		defer owned.Done()
		byLeader := map[int32][]kafkaFetchPart{}
		for _, part := range parts {
			byLeader[part.leader] = append(byLeader[part.leader], part)
		}
		var wg sync.WaitGroup
		for leader, parts := range byLeader {
			leader, parts := leader, parts
			wg.Add(1)
			go func() {
				defer wg.Done()
				req := kmsg.NewPtrFetchRequest()
				req.MaxWaitMillis = 500
				req.MinBytes = 1
				req.MaxBytes = 8 * 1024 * 1024
				target := kmsg.FetchRequestTopic{Topic: topic}
				if len(parts) > 0 {
					target.TopicID = parts[0].topicID
				}
				wanted := map[int32]kafkaFetchPart{}
				for _, p := range parts {
					wanted[p.id] = p
					r := kmsg.NewFetchRequestTopicPartition()
					r.Partition = p.id
					r.CurrentLeaderEpoch = p.epoch
					r.FetchOffset = p.offset
					r.PartitionMaxBytes = 1024 * 1024
					target.Partitions = append(target.Partitions, r)
				}
				req.Topics = []kmsg.FetchRequestTopic{target}
				maximum := int16(16)
				if target.TopicID == ([16]byte{}) {
					maximum = 12
				}
				rawResponse, e := client.Broker(int(leader)).Request(ctx, &kafkaLimitedFetch{FetchRequest: req, maximum: maximum})
				send := func(event kafkaFetchEvent) bool {
					select {
					case events <- event:
						return true
					case <-ctx.Done():
						return false
					}
				}
				if e != nil {
					for _, part := range parts {
						if !send(kafkaFetchEvent{partition: part.id, failed: true}) {
							return
						}
					}
					return
				}
				response := rawResponse.(*kmsg.FetchResponse)
				decompressor := kgo.DefaultDecompressor()
				for _, t := range response.Topics {
					if response.Version < 13 && t.Topic != topic || response.Version >= 13 && t.TopicID != target.TopicID {
						continue
					}
					for _, rp := range t.Partitions {
						part, ok := wanted[rp.Partition]
						if !ok {
							continue
						}
						decoded, next := kgo.ProcessFetchPartition(kgo.ProcessFetchPartitionOpts{Topic: topic, Partition: rp.Partition, Offset: part.offset}, &rp, decompressor, nil)
						for _, record := range decoded.Records {
							if !send(kafkaFetchEvent{record: record, partition: rp.Partition}) {
								return
							}
						}
						if decoded.Err != nil {
							if !send(kafkaFetchEvent{partition: rp.Partition, failed: true, errorCode: rp.ErrorCode}) {
								return
							}
						}
						if decoded.Err == nil {
							if !send(kafkaFetchEvent{partition: rp.Partition, next: next, end: true}) {
								return
							}
						}
					}
				}
			}()
		}
		wg.Wait()
		close(events)
	}()
	return events
}

func (c *KafkaClient) ConsumeRaw(ctx context.Context, topic string, req ConsumeReq) (RawConsume, error) {
	budget := MaxConsumeBytes
	return c.ConsumeRawFrom(ctx, topic, req, nil, &budget)
}
func (c *KafkaClient) ConsumeRawFrom(parent context.Context, topic string, req ConsumeReq, starts map[int32]int64, byteBudget *uint64) (RawConsume, error) {
	return c.consumeRawFrom(parent, topic, req, starts, byteBudget, false)
}

// ConsumeReplayRange seeks one partition and collects only the consecutive
// requested offsets. The host uses its original read for a non-dense result.
func (c *KafkaClient) ConsumeReplayRange(ctx context.Context, topic string, req ConsumeReq) (RawConsume, error) {
	if req.Partition == nil || *req.Partition < 0 || req.Start.Type != "offset" ||
		req.Start.Offset < 0 || req.Limit == 0 || req.Limit > 5000 ||
		req.KeyFilter != nil || req.ValueFilter != nil || req.FindFromBeginning {
		return RawConsume{}, core.Error{Kind: core.Invalid, Detail: "missing or unsupported Kafka replay range"}
	}
	budget := MaxConsumeBytes
	return c.consumeRawFrom(ctx, topic, req, nil, &budget, true)
}

func (c *KafkaClient) consumeRawFrom(parent context.Context, topic string, req ConsumeReq, starts map[int32]int64, byteBudget *uint64, dense bool) (RawConsume, error) {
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
	parts := []int32{}
	for _, key := range targets {
		if starts != nil {
			if _, ok := starts[key.Partition]; ok {
				parts = append(parts, key.Partition)
			}
		} else if req.Partition == nil || *req.Partition == key.Partition {
			parts = append(parts, key.Partition)
		}
	}
	if starts != nil {
		sort.Slice(parts, func(i, j int) bool { return parts[i] < parts[j] })
	} else if req.Partition != nil && len(parts) == 0 {
		return RawConsume{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("partition %d not in topic", *req.Partition)}
	}
	out := RawConsume{Messages: []RawMessage{}, Partitions: []PartitionRange{}}
	if len(parts) == 0 {
		return out, nil
	}
	limit := int64(min(max(req.Limit, 1), 5000))
	lease, e := c.leasePeek()
	if e != nil {
		return out, e
	}
	defer lease.Close()
	targets = make([]TopicPartition, len(parts))
	for i, p := range parts {
		targets[i] = TopicPartition{Topic: topic, Partition: p}
	}
	watermarks := c.BatchWatermarks(ctx, targets)
	available := make([]kafkaAvailable, 0, len(parts))
	for _, p := range parts {
		w, ok := watermarks[TopicPartition{Topic: topic, Partition: p}]
		if !ok {
			return out, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("could not read offsets for %s partition %d; retry after the broker recovers", topic, p)}
		}
		out.Partitions = append(out.Partitions, PartitionRange{Partition: p, Low: w.Low, High: w.High})
		available = append(available, kafkaAvailable{p, max(0, w.High-w.Low)})
	}
	effective := req.Start
	if req.FindFromBeginning && req.KeyFilter != nil {
		effective = StartPosition{Type: "beginning"}
	}
	timestampStarts := map[TopicPartition]int64{}
	if starts == nil && effective.Type == "timestamp" {
		if effective.TimestampMS < 0 {
			return out, kafkaCodeError(-186, "Set partition offset error")
		}
		timestampCtx, done := context.WithTimeout(ctx, 8*time.Second)
		timestampStarts, e = kafkaOffsetsForClient(timestampCtx, lease.client, targets, effective.TimestampMS, true)
		done()
		if e != nil {
			return out, kafkaOperationError(e, "Offset fetch error")
		}
	}
	takes := latestKafkaSplit(available, limit)
	cursor := map[int32]int64{}
	nextOffset := map[int32]int64{}
	var expected int64
	for _, p := range parts {
		w := watermarks[TopicPartition{Topic: topic, Partition: p}]
		start := w.Low
		if explicit, ok := starts[p]; ok {
			start = max(w.Low, min(explicit, w.High))
		} else {
			switch effective.Type {
			case "beginning":
				start = w.Low
			case "offset":
				start = max(w.Low, min(effective.Offset, w.High))
			case "timestamp":
				if offset, ok := timestampStarts[TopicPartition{Topic: topic, Partition: p}]; ok {
					if offset == -1 {
						start = w.High
					} else if offset >= 0 {
						start = offset
					}
				}
			default:
				start = max(w.Low, w.High-takes[p])
			}
		}
		cursor[p] = start
		nextOffset[p] = start
		expected += max(0, w.High-start)
	}
	if expected == 0 || (dense && (expected < limit || cursor[*req.Partition] != req.Start.Offset)) {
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
	rawCap := min(limit, expected)
	var filter *string
	if req.KeyFilter != nil {
		lower := cases.Lower(language.Und).String(*req.KeyFilter)
		filter = &lower
		rawCap = min(expected, 50000)
	}
	want := min(limit, expected)
	waitMS := uint64(5000)
	if req.MaxWaitMS != nil {
		waitMS = *req.MaxWaitMS
	}
	deadline := time.Now().Add(time.Duration(min(waitMS, uint64((1<<63-1)/int64(time.Millisecond)))) * time.Millisecond)
	doneParts := map[int32]bool{}
	var bytes uint64
	overBudget := false
	waveCtx, cancelWave := context.WithCancel(ctx)
	var pending sync.WaitGroup
	defer func() { cancelWave(); pending.Wait() }()
	retryAfter := map[int32]time.Time{}
	launch := func() <-chan kafkaFetchEvent {
		fetch := []kafkaFetchPart{}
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
	for int64(len(out.Messages)) < want && out.Scanned < rawCap && len(doneParts) < len(parts) {
		pollWait := min(time.Until(deadline), 250*time.Millisecond)
		if pollWait <= 0 {
			break
		}
		timer := time.NewTimer(pollWait)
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
				if !time.Now().Before(deadline) {
					break consume
				}
				events = launch()
				continue
			}
			if event.failed {
				retryAfter[event.partition] = time.Now().Add(500 * time.Millisecond)
				// The source fetcher handles these internally, outside poll().
				// Keep the equivalent control requests inside the remaining peek
				// deadline, rather than turning max_wait into a metadata timeout.
				recovery, done := context.WithDeadline(ctx, deadline)
				if event.errorCode == 1 { // OffsetOutOfRange: default auto.offset.reset=largest.
					latest, err := kafkaOffsetsForClient(recovery, lease.client, []TopicPartition{{Topic: topic, Partition: event.partition}}, -1, false)
					if err == nil {
						if offset, ok := latest[TopicPartition{Topic: topic, Partition: event.partition}]; ok {
							cursor[event.partition] = offset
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
				if dense && event.next > nextOffset[event.partition] {
					return out, nil
				}
				if event.next > cursor[event.partition] {
					cursor[event.partition] = event.next
				}
				if event.next >= watermarks[TopicPartition{Topic: topic, Partition: event.partition}].High {
					doneParts[event.partition] = true
				}
				continue
			}
			record := event.record
			if record == nil || record.Topic != topic {
				continue
			}
			next, ok := nextOffset[record.Partition]
			if !ok || record.Offset < next {
				continue
			}
			if dense && record.Offset != next {
				return out, nil
			}
			out.Scanned++
			high := watermarks[TopicPartition{Topic: topic, Partition: record.Partition}].High
			if filter != nil && (record.Key == nil || !strings.Contains(cases.Lower(language.Und).String(rustutf8.Lossy(record.Key)), *filter)) {
				nextOffset[record.Partition] = record.Offset + 1
				if record.Offset+1 >= high {
					doneParts[record.Partition] = true
				}
				continue
			}
			size := kafkaRawSize(record)
			if byteBudget != nil && (bytes > *byteBudget || size > *byteBudget-bytes) {
				overBudget = true
				break consume
			}
			out.Messages = append(out.Messages, kafkaRawMessage(record, size))
			bytes += size
			nextOffset[record.Partition] = record.Offset + 1
			if record.Offset+1 >= high {
				doneParts[record.Partition] = true
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	out.Incomplete = overBudget || (int64(len(out.Messages)) < want && len(doneParts) < len(parts))
	out.Truncated = out.Incomplete || (int64(len(out.Messages)) < expected && int64(len(out.Messages)) >= want)
	out.ScanCapped = filter != nil && out.Scanned >= rawCap && int64(len(out.Messages)) < want && len(doneParts) < len(parts)
	if out.Incomplete || out.Truncated || out.ScanCapped {
		for _, part := range parts {
			if next := nextOffset[part]; next < watermarks[TopicPartition{Topic: topic, Partition: part}].High {
				out.NextOffsets = append(out.NextOffsets, PartitionStart{Partition: part, Offset: next})
			}
		}
	}
	sort.SliceStable(out.Messages, func(i, j int) bool {
		a, b := out.Messages[i], out.Messages[j]
		return a.Partition < b.Partition || a.Partition == b.Partition && a.Offset < b.Offset
	})
	return out, nil
}

func kafkaRawSize(record *kgo.Record) uint64 {
	size := uint64(len(record.Key)) + uint64(len(record.Value))
	for _, header := range record.Headers {
		size += uint64(len(header.Key)) + uint64(len(header.Value))
	}
	return size
}

func kafkaRawMessage(record *kgo.Record, size uint64) RawMessage {
	message := RawMessage{
		Partition: record.Partition, Offset: record.Offset, Size: size,
		Key: ownedKafkaBytes(record.Key), Value: ownedKafkaBytes(record.Value),
		Headers: make([]RawHeader, len(record.Headers)),
	}
	for i, header := range record.Headers {
		message.Headers[i] = RawHeader{Key: header.Key, Value: ownedKafkaBytes(header.Value)}
	}
	if record.Attrs.TimestampType() >= 0 {
		if ms := record.Timestamp.UnixMilli(); ms != -1 {
			message.TimestampMS = &ms
		}
	}
	return message
}

// Exact metadata-refresh family in librdkafka rdkafka_fetcher.c. Other broker
// errors remain ordinary backed-off poll errors; none can create fake records.
func sourceFetchNeedsMetadata(code int16) bool {
	switch code {
	case 3, 5, 6, 8, 9, 56, 74, 75, 78, 100:
		return true
	}
	return false
}
func rememberFetchLocations(locations map[int32]kafkaFetchPart, topic string, md *kmsg.MetadataResponse) {
	for _, t := range md.Topics {
		if t.Topic == nil || *t.Topic != topic || t.ErrorCode != 0 {
			continue
		}
		for _, p := range t.Partitions {
			if p.ErrorCode != 0 || p.Leader < 0 {
				continue
			}
			locations[p.Partition] = kafkaFetchPart{id: p.Partition, leader: p.Leader, epoch: p.LeaderEpoch, topicID: t.TopicID}
		}
	}
}
