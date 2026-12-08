package runwithotto

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/channels"
	"strings"
	"unicode"
)

// ChannelRunTrigger is invoked only after Bridge's integration allowed-users
// policy. It uses the trusted daemon root for launches and chat identity for the
// recorded approver, exactly as the source channel trust model requires.
type ChannelRunTrigger struct {
	runtime    *Runtime
	rootUserID string
}

var _ channels.ChannelRunTrigger = (*ChannelRunTrigger)(nil)

func NewChannelRunTrigger(runtime *Runtime, rootUserID string) (*ChannelRunTrigger, error) {
	if runtime == nil || strings.TrimSpace(rootUserID) == "" {
		return nil, errors.New("channel run trigger requires actual runtime and trusted root user")
	}
	return &ChannelRunTrigger{runtime, rootUserID}, nil
}
func channelDecision(raw string) string {
	switch strings.TrimRight(strings.TrimSpace(raw), ".!") {
	case "approve", "approved", "yes", "lgtm", "/run approve", "/approve":
		return "approve"
	case "reject", "rejected", "no", "/run reject", "/reject":
		return "reject"
	}
	return ""
}
func channelRunArg(raw string) (string, bool) {
	text := strings.TrimSpace(raw)
	if rest, ok := strings.CutPrefix(text, "/run"); ok {
		if rest == "" || strings.IndexFunc(rest, unicode.IsSpace) == 0 {
			return strings.TrimSpace(rest), true
		}
		return "", false
	}
	const phrase = "run with otto"
	i := strings.Index(asciiLower(text), phrase)
	if i < 0 {
		return "", false
	}
	after := text[i+len(phrase):]
	if i == 0 || strings.HasPrefix(after, ":") {
		return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(after), ":")), true
	}
	return "", false
}
func (t *ChannelRunTrigger) Handle(ctx context.Context, in channels.ChannelTriggerInput) *channels.ChannelTriggerAck {
	ctx, done, err := t.runtime.admit(ctx)
	if err != nil {
		return nil
	}
	defer done()
	if decision := channelDecision(asciiLower(strings.TrimSpace(in.Text))); decision != "" {
		run, err := t.runtime.o.Service.repo.FindAwaitingForThread(ctx, in.WorkspaceID, in.Chat, in.Thread)
		if err != nil || run == nil {
			return nil
		}
		updated, err := t.runtime.Approve(ctx, run.ID, ApproveRequest{Decision: decision}, in.User)
		if err != nil {
			return &channels.ChannelTriggerAck{Reply: fmt.Sprintf("Couldn't %s the run: %s", decision, err)}
		}
		emoji := "✅"
		if decision == "reject" {
			emoji = "🛑"
		}
		return &channels.ChannelTriggerAck{Reply: fmt.Sprintf("%s *%s* — %s.", emoji, run.Title, updated.Status)}
	}
	arg, ok := channelRunArg(in.Text)
	if !ok {
		return nil
	}
	if arg == "" {
		return &channels.ChannelTriggerAck{Reply: "Usage: `/run <Jira key | GitHub/Confluence URL | finding:/story:/test:/report:<id>>` — or `/run <describe what you want>`."}
	}
	origin := OriginSlack
	if in.Channel == "telegram" {
		origin = OriginTelegram
	}
	run, err := t.runtime.Launch(ctx, in.WorkspaceID, t.rootUserID, origin, LaunchOrigin{KindChat: &in.Chat, Thread: in.Thread, User: &in.User}, LaunchRequest{SourceRef: &arg, SeedText: &arg})
	if err != nil {
		return &channels.ChannelTriggerAck{Reply: "Couldn't start the run: " + err.Error()}
	}
	return &channels.ChannelTriggerAck{Reply: fmt.Sprintf("🧪 *Run with Otto* started for *%s* — I'll post progress here, then ask you to approve before drafting a PR.", run.Title)}
}
