package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"otto/internal/channelmodel"
	"otto/internal/core"
	"strings"
)

func trimmedNotifyField(fields map[string]json.RawMessage, key string) *string {
	value, ok := stringSpec(fields, key)
	if !ok {
		return nil
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}
func (s *Service) executeChannelNotify(ctx context.Context, runID string, node Node, input json.RawMessage) (json.RawMessage, []string, error) {
	host := s.o.Channels
	if host == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: channel_notify (actual channel host unavailable)")
	}
	workspace, e := s.o.Store.RunWorkspaceID(ctx, runID)
	if e != nil {
		return nil, nil, e
	}
	// One column, source N5. Original persisted trigger metadata survives nodes
	// that replace their input completely; it is not taken from the hop chain.
	runInput, e := s.o.Store.RunInput(ctx, runID)
	if e != nil {
		runInput = json.RawMessage("null")
	}
	message := WorkflowNotifyMessage(node.Params, runInput, input)
	origin := bindingFields(runInput)
	originChannel, originChat, originThread := trimmedNotifyField(origin, "channel"), trimmedNotifyField(origin, "chat"), trimmedNotifyField(origin, "thread")
	var preferred *channelmodel.Channel
	if value, ok := stringSpec(bindingFields(node.Params), "channel"); ok && (value == "slack" || value == "telegram") {
		channel := channelmodel.Channel(value)
		preferred = &channel
	}
	integrations, e := host.Integrations.ListAllEnabled(ctx)
	if e != nil {
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "channel_notify: load integrations: " + e.Error()}
	}
	targets := WorkflowNotifyTargets(integrations, workspace, preferred)
	if len(targets) == 0 {
		return nil, nil, invalid("channel_notify: no enabled integration with a default chat configured")
	}
	sent := 0
	for _, integration := range targets {
		adapter := host.Transports.BuildAdapter(ctx, host.Secrets, integration)
		if adapter == nil {
			continue
		}
		chat, thread := WorkflowNotifyReplyTarget(integration, originChannel, originChat, originThread)
		if _, e := adapter.Send(ctx, chat, thread, message); e != nil {
			slog.Warn("channel_notify send failed", "error", e)
		} else {
			sent++
		}
	}
	if sent == 0 {
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "channel_notify: all sends failed"}
	}
	return encodeRaw(struct {
		Sent    int    `json:"sent"`
		Message string `json:"message"`
	}{sent, message}), []string{fmt.Sprintf("channel_notify: sent to %d integration(s)", sent)}, nil
}
