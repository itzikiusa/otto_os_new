package workflows

import (
	"encoding/json"
	"fmt"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/orderedjson"
	"otto/internal/secrets"
	"strings"
)

// WorkflowChannelHost borrows the same metadata, credential and actual transport
// factory as the host. It exposes no sender callback or graph endpoint override.
type WorkflowChannelHost struct {
	Integrations *channelsrepo.IntegrationsRepo
	Secrets      secrets.SecretStore
	Transports   *channels.Transports
}

func (h *WorkflowChannelHost) validate() error {
	if h == nil || h.Integrations == nil || nilInterface(h.Secrets) || h.Transports == nil || !h.Transports.Ready() {
		return fmt.Errorf("workflow channel host requires actual integrations, secrets and ready transports")
	}
	return nil
}

// The caller loads ListAllEnabled; the source target helper itself filters only
// workspace/push-channel/preference/nonblank default chat, preserving list order.
func WorkflowNotifyTargets(all []channelmodel.Integration, workspace string, preferred *channelmodel.Channel) []channelmodel.Integration {
	out := []channelmodel.Integration{}
	for _, integration := range all {
		if integration.WorkspaceID != workspace || integration.Channel == channelmodel.Webhook || preferred != nil && integration.Channel != *preferred || strings.TrimSpace(integration.ChannelID) == "" {
			continue
		}
		out = append(out, integration)
	}
	return out
}
func WorkflowNotifyReplyTarget(integration channelmodel.Integration, originChannel, originChat, originThread *string) (string, *string) {
	// Channel is one of the fixed ASCII enum strings. Equal byte lengths prevent
	// Unicode case folding (e.g. long-s) from widening source ASCII-only matching.
	same := originChannel != nil && len(*originChannel) == len(string(integration.Channel)) && strings.EqualFold(*originChannel, string(integration.Channel))
	if same && originChat != nil {
		return *originChat, originThread
	}
	return strings.TrimSpace(integration.ChannelID), nil
}
func WorkflowNotifyMessage(params, runInput, nodeInput json.RawMessage) string {
	fields := bindingFields(params)
	message, ok := stringSpec(fields, "message")
	if !ok {
		message = "Workflow notification"
	}
	substitutions := orderedjson.New()
	for _, raw := range []json.RawMessage{runInput, nodeInput} {
		value, e := orderedjson.Decode(raw)
		if e != nil {
			continue
		}
		if object, ok := value.(*orderedjson.Object); ok {
			object.Range(func(key string, value any) bool { substitutions.Set(key, value); return true })
		}
	}
	substitutions.Range(func(key string, value any) bool {
		replacement, ok := value.(string)
		if !ok {
			raw, _ := orderedjson.Marshal(value)
			replacement = string(raw)
		}
		message = strings.ReplaceAll(message, "{"+key+"}", replacement)
		return true
	})
	return message
}
