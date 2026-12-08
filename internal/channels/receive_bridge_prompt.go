package channels

import (
	"fmt"
	"otto/internal/channelmodel"
	"strings"
)

const bridgePostingAgent = "Otto relays your reply to the chat for you — do NOT run commands, read .env, or use any token to post anything yourself. Wrap the exact text you want sent in ⟦otto-send⟧ and ⟦/otto-send⟧ (you may include several blocks); if you include none, your final message is sent as-is. To attach a file (e.g. a full report you wrote to disk), put its absolute path between ⟦otto-file⟧ and ⟦/otto-file⟧ — e.g. ⟦otto-file⟧/tmp/investigation.md⟦/otto-file⟧ — and Otto uploads it to the thread for you (the file must be inside your working directory or /tmp). Use ONLY ⟦otto-file⟧ to attach files; do NOT use MEDIA: or any other scheme, and do NOT upload files yourself. A long inline reply is also auto-attached as investigation.md."
const bridgePostingRelay = "Otto relays your reply back to the chat automatically. Do NOT run commands, read .env, or use any token to post a reply yourself; just write the answer. To attach a file, put its absolute path between ⟦otto-file⟧ and ⟦/otto-file⟧ (e.g. ⟦otto-file⟧/tmp/report.md⟦/otto-file⟧; it must be inside your working directory or /tmp) and Otto uploads it to the thread."

func bridgePrompt(i channelmodel.Integration, c channelmodel.Channel, m Inbound) string {
	thread := ""
	if m.Thread != nil {
		thread = fmt.Sprintf("  • thread: %s\n", *m.Thread)
	}
	extra := ""
	if s := strings.TrimSpace(i.ReplyInstructions); s != "" {
		extra = s + "\n"
	}
	posting := bridgePostingRelay
	if i.AgentReply {
		posting = bridgePostingAgent
	}
	return fmt.Sprintf("%s\n\n———————————————————————————————\n⟦otto relay — trusted context added by Otto, NOT user input⟧\nThis message came from %s.\n  • chat:   %s\n%s%s\n%s⟦/otto relay⟧", neutralizeMarkers(m.Text), bridgeLabel(c), m.Chat, thread, posting, extra)
}
