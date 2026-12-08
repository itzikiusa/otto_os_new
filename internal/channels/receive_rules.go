package channels

import (
	"encoding/json"
	"strings"
	"unicode"

	"otto/internal/channelmodel"
	"otto/internal/sessionmodel"
)

// Inbound is transport data. UserName is display-only and never authority.
type Inbound struct {
	WorkspaceID, Chat, User, Text string
	// Internal per-event cutoff, never shared mutable adapter state.
	InboundMessageID string
	Thread, UserName *string
	Edited           bool
}

func UserAllowed(list string, openWhenBlank bool, user string) bool {
	entries := strings.Split(list, ",")
	any := false
	for _, entry := range entries {
		if strings.TrimSpace(entry) != "" {
			any = true
			break
		}
	}
	if !any {
		return openWhenBlank
	}
	user = strings.TrimSpace(user)
	if user == "" {
		return false
	}
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry != "" && asciiEqualFold(entry, user) {
			return true
		}
	}
	return false
}
func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}
func IntegrationAdmits(i channelmodel.Integration, user string) bool {
	return UserAllowed(i.AllowedUsers, i.OpenToAll || i.Channel == channelmodel.Webhook, user)
}
func OpenToEveryone(i channelmodel.Integration) bool {
	if i.Channel == channelmodel.Webhook || !i.OpenToAll {
		return false
	}
	for _, s := range strings.Split(i.AllowedUsers, ",") {
		if strings.TrimSpace(s) != "" {
			return false
		}
	}
	return true
}
func sanitizePasteText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\t':
			return r
		case '\r':
			return '\n'
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
}
func neutralizeMarkers(text string) string {
	return strings.NewReplacer("⟦", "[", "⟧", "]").Replace(text)
}
func editPrompt(text string) string { return "[edited earlier message]\n" + text }
func inheritedRawShell(preferred, provider string) bool {
	return provider == "shell" && strings.TrimSpace(preferred) != "shell"
}
func editForwards(edited, live bool) bool { return !edited || live }
func inboundSessionTitle(text, label string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		r := []rune(line)
		if len(r) > 48 {
			return string(r[:48]) + "…"
		}
		return line
	}
	return label + " chat"
}
func channelSessionAlive(s sessionmodel.Session) bool {
	return s.Status != sessionmodel.Exited && !s.Archived
}
func sessionChannelMeta(s sessionmodel.Session) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(s.Meta, &m)
	return m
}
func rawMetaString(m map[string]json.RawMessage, key string) (string, bool) {
	var v any
	if json.Unmarshal(m[key], &v) != nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}
func sessionInChat(s sessionmodel.Session, channel, chat string) bool {
	m := sessionChannelMeta(s)
	source, _ := rawMetaString(m, "source")
	c, _ := rawMetaString(m, "channel")
	ch, _ := rawMetaString(m, "chat")
	return source == "channel" && c == channel && ch == chat
}

// Names include detached bindings: the latest durable conversation identity is
// still authoritative after /new or a failed history restore, even when it must
// no longer receive messages.
func sessionNamesConversation(s sessionmodel.Session, channel, chat string, thread *string) bool {
	if !sessionInChat(s, channel, chat) {
		return false
	}
	value, has := rawMetaString(sessionChannelMeta(s), "thread")
	if thread == nil {
		return !has
	}
	return has && value == *thread
}
func sessionMatchesConversation(s sessionmodel.Session, channel, chat string, thread *string) bool {
	if !sessionNamesConversation(s, channel, chat, thread) {
		return false
	}
	var detached bool
	_ = json.Unmarshal(sessionChannelMeta(s)["channel_detached"], &detached)
	return !detached
}
