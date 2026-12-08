package brokers

import (
	"context"
	"sort"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/core"
	"otto/internal/redact"
	"otto/internal/rustutf8"
)

func boundedConsumeReq(req ConsumeReq) ConsumeReq {
	req.Limit = min(max(req.Limit, 1), 5000)
	if req.MaxWaitMS != nil {
		wait := min(*req.MaxWaitMS, uint64(30000))
		req.MaxWaitMS = &wait
	}
	return req
}

func (s *Service) Consume(ctx context.Context, id, topic string, req ConsumeReq) (ConsumeResp, error) {
	return s.ConsumeWith(ctx, id, topic, req, ConsumeOpts{})
}
func (s *Service) ConsumeWith(parent context.Context, id, topic string, req ConsumeReq, options ConsumeOpts) (ConsumeResp, error) {
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (ConsumeResp, error) {
		budget := MaxConsumeBytes
		var raw RawConsume
		var err error
		if options.ExactOffsets != nil {
			if len(*options.ExactOffsets) > 5000 {
				return ConsumeResp{}, core.Error{Kind: core.Invalid, Detail: "exact_offsets: at most 5000 entries per call"}
			}
			raw, err = g.client.ConsumeRawExact(ctx, topic, boundedConsumeReq(req), *options.ExactOffsets, &budget)
		} else {
			var starts map[int32]int64
			if options.StartOffsets != nil {
				starts = make(map[int32]int64, len(*options.StartOffsets))
				for _, start := range *options.StartOffsets {
					starts[start.Partition] = start.Offset
				}
			}
			raw, err = g.client.ConsumeRawFrom(ctx, topic, boundedConsumeReq(req), starts, &budget)
		}
		if err != nil {
			return ConsumeResp{}, err
		}
		var schemas map[int32]*ParsedAvroSchema
		if g.registry != nil {
			ids := make(map[int32]bool)
			valueAvro := req.Decode == Auto || req.Decode == Avro || req.Decode == ""
			for _, message := range raw.Messages {
				if id, _, ok := ConfluentFrame(message.Key); ok {
					ids[id] = true
				}
				if valueAvro {
					if id, _, ok := ConfluentFrame(message.Value); ok {
						ids[id] = true
					}
				}
			}
			ordered := make([]int32, 0, len(ids))
			for id := range ids {
				ordered = append(ordered, id)
			}
			sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
			schemas = g.registry.ParsedSchemasByIDs(ctx, ordered)
		}
		return decodeBatch(raw, req, schemas, options.Preview), nil
	})
}

func decodeKV(bytes []byte, format ValueFormat, schemas map[int32]*ParsedAvroSchema) *DecodedPayload {
	if bytes == nil {
		return nil
	}
	if format == Auto || format == Avro || format == "" {
		if id, body, ok := ConfluentFrame(bytes); ok {
			if schema := schemas[id]; schema != nil {
				if value, err := AvroToJSONWith(schema, body); err == nil {
					if payload, err := AvroPayload(value, id, bytes); err == nil {
						return &payload
					}
				}
			}
		}
	}
	payload := DecodePayload(bytes, format)
	return &payload
}

// Decode/filter/mask runs in the caller's owned Go operation. No detached CPU
// worker may outlive its generation; the source blocking pass is uncancellable.
func decodeBatch(raw RawConsume, req ConsumeReq, schemas map[int32]*ParsedAvroSchema, preview bool) ConsumeResp {
	lower := cases.Lower(language.Und)
	var filter *string
	if req.ValueFilter != nil {
		value := lower.String(*req.ValueFilter)
		filter = &value
	}
	masked := req.Mask != nil && *req.Mask
	out := ConsumeResp{Messages: make([]KafkaMessage, 0, len(raw.Messages)), Partitions: raw.Partitions, Truncated: raw.Truncated, Masked: masked}
	for _, rawMessage := range raw.Messages {
		key, value := decodeKV(rawMessage.Key, Auto, schemas), decodeKV(rawMessage.Value, req.Decode, schemas)
		if filter != nil && (value == nil || !strings.Contains(lower.String(value.Text), *filter)) {
			continue
		}
		message := KafkaMessage{Partition: rawMessage.Partition, Offset: rawMessage.Offset, TimestampMS: rawMessage.TimestampMS, Key: key, Value: value, SizeBytes: rawMessage.Size, Headers: make([]MessageHeader, 0, len(rawMessage.Headers))}
		for _, header := range rawMessage.Headers {
			message.Headers = append(message.Headers, MessageHeader{Key: header.Key, Value: rustutf8.Lossy(header.Value)})
		}
		if masked {
			if key != nil {
				key.Text = redact.RedactText(key.Text).Value
				key.RawBase64 = nil
			}
			if value != nil {
				value.Text = redact.RedactText(value.Text).Value
				value.RawBase64 = nil
			}
			for i := range message.Headers {
				message.Headers[i].Value = redact.RedactText(message.Headers[i].Value).Value
			}
		}
		if preview && value != nil {
			ToPreview(value)
		}
		out.Messages = append(out.Messages, message)
	}
	return out
}
