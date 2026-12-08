package channels

import (
	"context"
	"fmt"
	"otto/internal/sessionmodel"
	"strings"
)

const bridgeHelp = "Otto quick commands:\n/help     — show this message\n/sessions — list active agent sessions started from this chat\n/stop     — stop the session bound to this chat/thread\n/new      — detach the current session so the next message starts fresh\n/restart  — restart the current session (equivalent to /new)\n/who      — show which session this conversation is mapped to"

func bridgeStatus(s sessionmodel.Status) string {
	switch s {
	case sessionmodel.Running:
		return "Running"
	case sessionmodel.Working:
		return "Working"
	case sessionmodel.Idle:
		return "Idle"
	case sessionmodel.Exited:
		return "Exited"
	case sessionmodel.Reconnectable:
		return "Reconnectable"
	}
	return string(s)
}
func (b *Bridge) handleCommand(ctx context.Context, a Adapter, m Inbound, trim string) bool {
	words := strings.Fields(trim)
	if len(words) == 0 {
		return false
	}
	cmd := words[0]
	send := func(s string) { _, _ = a.Send(ctx, m.Chat, m.Thread, s) }
	k := bridgeConversation(a.Channel(), m)
	switch cmd {
	case "/help":
		send(bridgeHelp)
	case "/sessions":
		list, e := b.liveSessions(ctx, m.WorkspaceID)
		if e != nil {
			send("Error listing sessions.")
			return true
		}
		lines := []string{}
		for _, s := range list {
			if channelSessionAlive(s) && sessionInChat(s, string(a.Channel()), m.Chat) {
				title := s.Title
				if title == "" {
					title = s.ID
				}
				lines = append(lines, fmt.Sprintf("• %s — %s", title, bridgeStatus(s.Status)))
			}
		}
		if len(lines) == 0 {
			send("No active sessions for this chat.")
		} else {
			send(strings.Join(lines, "\n"))
		}
	case "/stop":
		conv := b.conversations.reserve(k)
		defer conv.Close()
		if conv.Wait(ctx) != nil {
			return true
		}
		id := b.lookupLiveSession(ctx, k)
		b.unmap(k)
		conv.Close()
		if id == "" {
			send("No session mapped to this conversation.")
		} else {
			_ = b.manager.KillSession(ctx, id)
			b.mirror.Cancel(id)
			send("stopped")
		}
	case "/new", "/restart":
		if e := b.detachConversation(ctx, k); e != nil {
			_, _ = a.SendNotice(ctx, m.Chat, m.Thread, "Could not confirm a fresh conversation. Try again before sending your next message.")
			return true
		}
		if cmd == "/new" {
			send("new session will start on your next message")
		} else {
			send("session restarted — next message starts a new session")
		}
	case "/who":
		conv := b.conversations.reserve(k)
		defer conv.Close()
		if conv.Wait(ctx) != nil {
			return true
		}
		id := b.lookupLiveSession(ctx, k)
		conv.Close()
		if id == "" {
			send("No session is mapped to this conversation.")
		} else if s, e := b.manager.Get(ctx, id); e == nil {
			title := s.Title
			if title == "" {
				title = s.ID
			}
			send(fmt.Sprintf("This conversation is mapped to: %s — %s", title, bridgeStatus(s.Status)))
		} else {
			send(fmt.Sprintf("Mapped to session %s (not found)", id))
		}
	default:
		return false
	}
	return true
}
