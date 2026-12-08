package product

import (
	"context"
	"strings"
	"testing"

	"otto/internal/agentrun"
	"otto/internal/productrepo"
)

func TestDiscoveryReplyRelinksBeforeAgentMessageAndNeverAutoApplies(t *testing.T) {
	for _, failAgent := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "agent-message-failure"}[failAgent], func(t *testing.T) {
			o, r := runtimeFixture(t)
			ctx := context.Background()
			d := &DiscoveryChat{options: DiscoveryChatOptions{Runtime: r}}
			story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Discovery", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
			if e != nil {
				t.Fatal(e)
			}
			chat, e := o.Repository.CreateDiscoveryChat(ctx, productrepo.NewDiscoveryChat{StoryID: story.ID, WorkspaceID: story.WorkspaceID, CWD: t.TempDir(), Title: "Discovery", CreatedBy: "owner"})
			if e != nil {
				t.Fatal(e)
			}
			if e = o.Repository.SetDiscoveryChatSession(ctx, chat.ID, "deleted-session"); e != nil {
				t.Fatal(e)
			}
			chat.SessionID = ptr("deleted-session")
			user, e := o.Repository.AddDiscoveryChatMessage(ctx, productrepo.NewDiscoveryChatMessage{ChatID: chat.ID, Role: "user", Body: "research"})
			if e != nil {
				t.Fatal(e)
			}
			if failAgent {
				if _, e = o.Store.Writer.Exec(`CREATE TRIGGER private_discovery_agent_fail BEFORE INSERT ON product_discovery_chat_messages WHEN NEW.role='agent' BEGIN SELECT RAISE(ABORT,'owned agent message failure'); END`); e != nil {
					t.Fatal(e)
				}
			}
			out, e := d.persistReply(ctx, chat, user, agentrun.TurnResult{SessionID: "actual-replacement-result", Reply: "Proposed only.\n```json\n{\"actions\":[{\"type\":\"add_notes\",\"notes\":[{\"body\":\"not applied\"}]}]}\n```"})
			if failAgent && e == nil || !failAgent && e != nil {
				t.Fatal(e)
			}
			after, e := o.Repository.GetDiscoveryChat(ctx, chat.ID)
			if e != nil || after == nil || after.SessionID == nil || *after.SessionID != "actual-replacement-result" {
				t.Fatal("source early session link must remain", after, e)
			}
			rows, e := o.Repository.GetDiscoveryChatMessages(ctx, chat.ID)
			if e != nil {
				t.Fatal(e)
			}
			if failAgent {
				if len(rows) != 1 || rows[0].ID != user.ID {
					t.Fatal(rows)
				}
			} else {
				if len(rows) != 2 || out.UserMessage.ID != user.ID || out.AgentMessage.Body != "Proposed only." || out.AgentMessage.ActionsJSON == nil || !strings.Contains(*out.AgentMessage.ActionsJSON, "add_notes") || out.AgentMessage.MetaJSON != nil {
					t.Fatal(out, rows)
				}
			}
			notes, e := o.Repository.ListNotes(ctx, story.ID)
			if e != nil || len(notes) != 0 {
				t.Fatal("reply application was not explicitly approved", notes, e)
			}
		})
	}
}
