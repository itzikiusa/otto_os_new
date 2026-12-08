package product

import (
	"context"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/productrepo"
	"testing"
)

func TestRefinementReplyPublishesSuggestedThenAgentMessageAndSourceEventMetadata(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	u := identity.User{ID: "owner"}
	s, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Keep story title", Stage: "draft", TreeKind: "story", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	th, e := o.Repository.CreateRefinementThread(ctx, productrepo.NewRefinementThread{StoryID: s.ID, WorkspaceID: "ws", CWD: t.TempDir(), Title: "Refine", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	user, e := o.Repository.CreateRefinementMessage(ctx, productrepo.NewRefinementMessage{ThreadID: th.ID, Role: "user", Body: "Update"})
	if e != nil {
		t.Fatal(e)
	}
	sub := o.Events.Subscribe()
	defer sub.Close()
	out, e := r.persistRefinementReply(ctx, u, s, th, user, `{"reply":"done","updated_story_md":"  # New body\n ","summary":"Tightened"}`)
	if e != nil {
		t.Fatal(e)
	}
	if !out.StoryUpdated || out.VersionNo == nil || *out.VersionNo != 1 || out.UserMessage.ID != user.ID || out.AgentMessage.Body != "done" {
		t.Fatal(out)
	}
	if out.AgentMessage.MetaJSON == nil || *out.AgentMessage.MetaJSON != `{"story_updated":true,"version_no":1}` {
		t.Fatal(out.AgentMessage)
	}
	v, e := o.Repository.LatestVersionOfKind(ctx, s.ID, "suggested")
	if e != nil || v == nil || v.BodyMD != "  # New body\n " || v.Title != s.Title || v.CreatedBy != u.ID || v.ChangeNotes == nil || *v.ChangeNotes != "Tightened" {
		t.Fatal(v, e)
	}
	ev, e := sub.TryRecv()
	if e != nil || ev.(events.ProductChanged).Section != "refine" || ev.(events.ProductChanged).Status != "suggested" {
		t.Fatal(ev, e)
	}
	rows, e := o.Repository.ListEvents(ctx, s.ID, ptr("refine"))
	if e != nil || len(rows) != 1 || rows[0].Kind != "refined" || rows[0].Summary != "Tightened" || rows[0].MetaJSON == nil || *rows[0].MetaJSON != `{"thread_id":"`+th.ID+`","version_no":1}` {
		t.Fatal(rows, e)
	}
}
func TestRefinementMalformedReplyAndBestEffortEventKeepActualAgentMessage(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	u := identity.User{ID: "owner"}
	s, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "T", Stage: "draft", TreeKind: "story", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	th, e := o.Repository.CreateRefinementThread(ctx, productrepo.NewRefinementThread{StoryID: s.ID, WorkspaceID: "ws", CWD: t.TempDir(), Title: "Refine", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	user, e := o.Repository.CreateRefinementMessage(ctx, productrepo.NewRefinementMessage{ThreadID: th.ID, Role: "user", Body: "Discuss"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Store.Writer.Exec(`CREATE TRIGGER private_refinement_event_fail BEFORE INSERT ON product_events BEGIN SELECT RAISE(ABORT,'owned event failure'); END`); e != nil {
		t.Fatal(e)
	}
	out, e := r.persistRefinementReply(ctx, u, s, th, user, "raw words preserved")
	if e != nil || out.StoryUpdated || out.VersionNo != nil || out.AgentMessage.Body != "raw words preserved" || out.AgentMessage.MetaJSON == nil || *out.AgentMessage.MetaJSON != `{"story_updated":false,"version_no":null}` {
		t.Fatal(out, e)
	}
	rows, e := o.Repository.ListRefinementMessages(ctx, th.ID)
	if e != nil || len(rows) != 2 || rows[0].ID != user.ID || rows[1].ID != out.AgentMessage.ID {
		t.Fatal(rows, e)
	}
	versions, e := o.Repository.ListVersions(ctx, s.ID)
	if e != nil || len(versions) != 0 {
		t.Fatal(versions, e)
	}
}
