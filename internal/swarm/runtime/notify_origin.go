package runtime

import (
	"context"
	"otto/internal/channelmodel"
	"otto/internal/swarmrepo"
	"strings"
)

// NotifyOrigin is the source best-effort reply path. The exact shared factory,
// integration store and secret authority are borrowed, not re-created here.
func (h *Host) NotifyOrigin(parent context.Context, project swarmrepo.SwarmProject, text string) {
	if project.OriginChannel == nil || project.OriginChat == nil {
		return
	}
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return
	}
	defer release()
	switch *project.OriginChannel {
	case "webhook":
		_, _ = h.options.Transports.Webhook(project.OriginChat).SendFormatted(ctx, project.ID, project.OriginThread, text)
	case "slack", "telegram":
		if strings.TrimSpace(*project.OriginChat) == "" {
			return
		}
		channel := channelmodel.Slack
		if *project.OriginChannel == "telegram" {
			channel = channelmodel.Telegram
		}
		integration, e := h.integrations.Get(ctx, project.WorkspaceID, channel)
		if e != nil || integration == nil {
			return
		}
		if adapter := h.options.Transports.BuildAdapter(ctx, h.options.Secrets, *integration); adapter != nil {
			_, _ = adapter.SendFormatted(ctx, *project.OriginChat, project.OriginThread, text)
		}
	}
}
