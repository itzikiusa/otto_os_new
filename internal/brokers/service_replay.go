package brokers

import (
	"context"
	"otto/internal/chronotime"

	"otto/internal/core"
	"otto/internal/orderedjson"
)

func (s *Service) startReplayRecovery() {
	if s.options.Ops == nil {
		return
	}
	boot := chronotime.Now()
	s.background.Add(1)
	go func() { defer s.background.Done(); _, _ = s.options.Ops.MarkInterruptedReplays(s.ctx, boot) }()
}

func replaySelection(selector ReplaySelector, messages []RawMessage) []RawMessage {
	if selector.Type != "offset_range" {
		return messages
	}
	out := messages[:0]
	for _, message := range messages {
		if message.Partition == selector.Partition && message.Offset >= selector.From && message.Offset <= selector.To {
			out = append(out, message)
		}
	}
	return out
}
func selectorToConsumeReq(selector ReplaySelector) (ConsumeReq, error) {
	valid := false
	switch selector.Type {
	case "latest":
		valid = selector.Count >= 1 && selector.Count <= 5000
	case "timestamp":
		valid = selector.Limit >= 1 && selector.Limit <= 5000
	case "offset_range":
		valid = selector.Partition >= 0 && selector.From >= 0 && selector.To >= selector.From && selector.To-selector.From < 5000
	}
	if !valid {
		return ConsumeReq{}, core.Error{Kind: core.Invalid, Detail: "Replay requires 1–5000 messages or an inclusive range of at most 5000 non-negative offsets in a non-negative partition."}
	}
	req := ConsumeReq{Decode: Auto}
	var wait uint64
	switch selector.Type {
	case "latest":
		req.Start = StartPosition{Type: "latest"}
		req.Limit = selector.Count
		wait = 10000
	case "timestamp":
		req.Start = StartPosition{Type: "timestamp", TimestampMS: selector.TimestampMS}
		req.Limit = selector.Limit
		wait = 15000
	case "offset_range":
		partition := selector.Partition
		req.Partition = &partition
		req.Start = StartPosition{Type: "offset", Offset: selector.From}
		req.Limit = uint64(selector.To - selector.From + 1)
		wait = 30000
	}
	req.MaxWaitMS = &wait
	return req, nil
}
func (s *Service) Replay(parent context.Context, id string, req ReplayReq, userID string) (ReplayResp, error) {
	consume, err := selectorToConsumeReq(req.Selector)
	if err != nil {
		return ReplayResp{}, err
	}
	return withServiceLease(parent, s, id, func(ctx context.Context, g *connectionGeneration) (ReplayResp, error) {
		raw, err := g.client.ConsumeRaw(ctx, req.SourceTopic, consume)
		if err != nil {
			return ReplayResp{}, err
		}
		if raw.Incomplete {
			return ReplayResp{}, core.Error{Kind: core.Invalid, Detail: "Replay selection exceeded the 16 MiB read budget or could not be read completely before its deadline. Narrow the selection and retry; no messages were published."}
		}
		messages := replaySelection(req.Selector, raw.Messages)
		return publishReplay(ctx, s.options.Ops, id, req, messages, func(ctx context.Context, replayID string) {
			detail := orderedjson.New()
			detail.Set("replay_id", replayID)
			detail.Set("source_topic", req.SourceTopic)
			detail.Set("target_topic", req.TargetTopic)
			detail.Set("messages", len(messages))
			s.AuditWrite(ctx, id, userID, "replay.start", detail)
		}, func(ctx context.Context, message RawMessage) (ProduceResp, error) {
			return g.client.ProduceRaw(ctx, req.TargetTopic, nil, message.Key, message.Value, message.Headers)
		})
	})
}

func freezeReplayRequest(req ReplayReq) ReplayReq {
	if req.Transform != nil {
		transform := *req.Transform
		if transform.SetKey != nil {
			value := *transform.SetKey
			transform.SetKey = &value
		}
		if transform.AddHeader != nil {
			value := *transform.AddHeader
			transform.AddHeader = &value
		}
		req.Transform = &transform
	}
	return req
}

// ReplayOwned is the source route's detached publication task. Cancellation
// stops the HTTP waiter; accepted publication/audit belongs to Service.Close.
func (s *Service) ReplayOwned(parent context.Context, id string, req ReplayReq, userID string) (ReplayResp, error) {
	if err := parent.Err(); err != nil {
		return ReplayResp{}, err
	}
	ctx, done, err := s.operation(parent)
	if err != nil {
		return ReplayResp{}, err
	}
	defer done()
	req = freezeReplayRequest(req)
	type result struct {
		response ReplayResp
		err      error
	}
	finished := make(chan result, 1)
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		response, err := func() (response ReplayResp, err error) {
			defer func() {
				if recover() != nil {
					err = core.Error{Kind: core.Internal, Detail: "replay task failed: publication panicked"}
				}
			}()
			response, err = s.Replay(s.ctx, id, req, userID)
			if err != nil {
				return response, err
			}
			detail := orderedjson.New()
			detail.Set("source_topic", req.SourceTopic)
			detail.Set("target_topic", req.TargetTopic)
			detail.Set("count", response.Count)
			detail.Set("replay_id", response.ReplayID)
			detail.Set("error", response.Error)
			detail.Set("evidence_saved", response.EvidenceSaved)
			s.AuditWrite(s.ctx, id, userID, "replay", detail)
			return response, nil
		}()
		finished <- result{response, err}
	}()
	select {
	case result := <-finished:
		return result.response, result.err
	case <-ctx.Done():
		return ReplayResp{}, ctx.Err()
	}
}
