package brokers

import (
	"bytes"
	"context"
	"fmt"
	"unicode/utf8"

	"otto/internal/brokersrepo"
	"otto/internal/core"
)

const replayCheckpointEvery = 100

func replayKeyPreview(key []byte) *string {
	if key == nil || !utf8.Valid(key) {
		return nil
	}
	trimmed := bytes.TrimRight(key, "\x00")
	cut, count := 0, 0
	for cut < len(trimmed) && count < 64 {
		_, size := utf8.DecodeRune(trimmed[cut:])
		cut += size
		count++
	}
	preview := string(trimmed[:cut])
	if cut < len(trimmed) {
		preview += "…"
	}
	return &preview
}

// The same publisher path serves the actual Kafka adapter and the source's
// deterministic failure seam. Only acknowledged sends enter evidence.
func publishReplay(ctx context.Context, ops *brokersrepo.OpsRepo, clusterID string, req ReplayReq, messages []RawMessage, onStart func(context.Context, string), send func(context.Context, RawMessage) (ProduceResp, error)) (response ReplayResp, err error) {
	response = ReplayResp{ReplayID: core.NewID(), SourceTopic: req.SourceTopic, TargetTopic: req.TargetTopic, Evidence: make([]ReplayEvidence, 0, len(messages))}
	if err = ctx.Err(); err != nil {
		return response, err
	}
	tracked, armed := false, false
	defer func() {
		if recover() != nil {
			err = core.Error{Kind: core.Internal, Detail: "broker task: replay publish panicked"}
		}
		if armed && tracked && ops != nil {
			// A cancelled caller cannot cancel the drop guard's write. This runs
			// within its owned publisher operation, so host shutdown joins it.
			persisted := ops.UpdateReplay(context.WithoutCancel(ctx), response.ReplayID, int64(len(response.Evidence)), response.Evidence, "interrupted")
			response.EvidenceSaved = persisted == nil
		}
	}()
	if ops != nil {
		row, startErr := ops.StartReplay(ctx, clusterID, req.SourceTopic, req.TargetTopic)
		if startErr != nil {
			if ctx.Err() != nil {
				return response, ctx.Err()
			}
			message := fmt.Sprintf("Replay not started: its evidence record could not be created (%s). No messages were published.", startErr)
			response.Error = &message
			return response, nil
		}
		response.ReplayID = row.ID
		tracked = true
	}
	if onStart != nil {
		onStart(ctx, response.ReplayID)
	}
	armed = true
	for _, message := range messages {
		if ctx.Err() != nil {
			return response, ctx.Err()
		}
		preview := replayKeyPreview(message.Key)
		if transform := req.Transform; transform != nil {
			if transform.SetKey != nil {
				message.Key = []byte(*transform.SetKey)
			}
			if transform.AddHeader != nil {
				key, value := transform.AddHeader[0], transform.AddHeader[1]
				found := false
				for i, header := range message.Headers {
					if header.Key == key {
						message.Headers[i] = RawHeader{Key: key, Value: []byte(value)}
						found = true
						break
					}
				}
				if !found {
					message.Headers = append(message.Headers, RawHeader{Key: key, Value: []byte(value)})
				}
			}
		}
		partition, offset := message.Partition, message.Offset
		ack, sendErr := send(ctx, message)
		if sendErr != nil {
			if ctx.Err() != nil {
				return response, ctx.Err()
			}
			failure := fmt.Sprintf("Replay stopped after %d acknowledged messages: %s. The failed send may also have reached Kafka; retrying can duplicate messages.", len(response.Evidence), sendErr)
			response.Error = &failure
			break
		}
		response.Evidence = append(response.Evidence, ReplayEvidence{Partition: partition, Offset: offset, KeyPreview: preview, TargetPartition: ack.Partition, TargetOffset: ack.Offset})
		response.Count = uint64(len(response.Evidence))
		if tracked && len(response.Evidence)%replayCheckpointEvery == 0 {
			_ = ops.UpdateReplay(ctx, response.ReplayID, int64(len(response.Evidence)), response.Evidence, "running")
		}
	}
	if ctx.Err() != nil {
		return response, ctx.Err()
	}
	armed = false
	if tracked && ops != nil {
		status := "done"
		if response.Error != nil {
			status = "failed"
		}
		if saveErr := ops.UpdateReplay(ctx, response.ReplayID, int64(len(response.Evidence)), response.Evidence, status); saveErr == nil {
			response.EvidenceSaved = true
		} else {
			failure := fmt.Sprintf("Evidence could not be saved: %s. Keep the returned evidence; retrying can duplicate messages.", saveErr)
			if response.Error != nil {
				failure = *response.Error + " " + failure
			}
			response.Error = &failure
		}
	}
	return response, nil
}
