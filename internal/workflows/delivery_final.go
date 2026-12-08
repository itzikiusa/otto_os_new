package workflows

import (
	"context"
	"encoding/json"
	"log/slog"
	"otto/internal/redact"
	"otto/internal/transcript"
	"strings"
)

// deliverWorkflowResult is source best-effort delivery. It sends through actual
// borrowed authorities; it never writes a fabricated delivered flag or changes
// run status to hide an outbound error. The driver owns and joins this call.
func (s *Service) deliverWorkflowResult(ctx context.Context, workflow Workflow, states []NodeRunState, status RunStatus, proofPackID *string, input json.RawMessage, finalOutput []byte) {
	target := ResolveWorkflowChatTarget(workflow, input)
	fields := bindingFields(input)
	webhook, hasWebhook := stringSpec(fields, "result_webhook")
	if !hasWebhook || webhook == "" {
		webhook, hasWebhook = stringSpec(fields, "callback_url")
	}
	hasWebhook = hasWebhook && webhook != ""
	if target == nil && !hasWebhook {
		return
	}
	brief, full := BuildWorkflowRunSummary(workflow, states, status, proofPackID)
	brief = redact.RedactText(brief).Value
	filename := "summary.md"
	content := []byte(redact.RedactText(full).Value)
	// nil means None; a present empty deliverable still uses final-output.md.
	if finalOutput != nil {
		filename = "final-output.md"
		content = []byte(redact.RedactText(transcript.LossyUTF8(finalOutput)).Value)
	}
	if target != nil {
		host := s.o.Channels
		if host == nil {
			slog.Debug("workflow result actual channel host unavailable")
		} else if integration, err := host.Integrations.Get(ctx, target.WorkspaceID, target.Channel); err == nil && integration != nil {
			// Source send_to refuses a blank chat before the first secret read. On
			// success, source builds a fresh upload adapter (a second credential read).
			if strings.TrimSpace(target.Chat) != "" {
				if adapter := host.Transports.BuildAdapter(ctx, host.Secrets, *integration); adapter != nil {
					if _, err := adapter.SendFormatted(ctx, target.Chat, target.Thread, brief); err == nil {
						if upload := host.Transports.BuildAdapter(ctx, host.Secrets, *integration); upload != nil {
							if err := upload.Upload(ctx, target.Chat, target.Thread, filename, content); err != nil {
								slog.Debug("workflow result upload failed", "error", err)
							}
						}
					} else {
						slog.Debug("workflow result chat send failed", "error", err)
					}
				}
			}
		}
	}
	if hasWebhook {
		if s.o.Delivery == nil {
			slog.Debug("workflow result actual webhook delivery service unavailable")
			return
		}
		if err := s.o.Delivery.DeliverWebhook(ctx, webhook, brief, filename, content); err != nil {
			slog.Debug("workflow result webhook delivery failed", "error", err)
		}
	}
}
