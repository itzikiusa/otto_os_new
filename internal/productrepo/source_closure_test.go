package productrepo

import (
	"context"
	"testing"
)

func TestSourceUpdateQuestionPatchesStatusAndAnswerLeavesTextUnchanged(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	q, e := r.CreateQuestion(ctx, NewQuestion{StoryID: "s", Text: "What is the acceptance criterion?", Rationale: "Need clarity", Category: "requirements", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	v, e := r.UpdateQuestion(ctx, q.ID, QuestionPatch{Status: ptr("answered"), Answer: ptr(ptr("The criterion is X"))})
	if e != nil {
		t.Fatal(e)
	}
	if v.Text != "What is the acceptance criterion?" {
		t.Fatal(v)
	}
	if v.Status != "answered" {
		t.Fatal(v)
	}
	if v.Answer == nil || *v.Answer != "The criterion is X" {
		t.Fatal(v)
	}
}
func TestSourceDeleteStoryRemovesStoryAndVersions(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.AddVersion(ctx, NewVersion{StoryID: s.ID, Kind: "source", Title: "v1", BodyMD: "body", CreatedBy: "u"}); e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetStory(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	before, e := r.ListVersions(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(before) != 1 {
		t.Fatal(before)
	}
	if e = r.DeleteStory(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetStory(ctx, s.ID); e == nil {
		t.Fatal("story retained")
	}
	after, e := r.ListVersions(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(after) != 0 {
		t.Fatal(after)
	}
}
func TestSourceDeleteStoryFailingLateKeepsEveryChildRow(t *testing.T) {
	db, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.AddVersion(ctx, NewVersion{StoryID: s.ID, Kind: "source", Title: "v1", BodyMD: "body", CreatedBy: "u"}); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`CREATE TRIGGER block_story_delete BEFORE DELETE ON product_stories BEGIN SELECT RAISE(ABORT,'blocked'); END`); e != nil {
		t.Fatal(e)
	}
	if e = r.DeleteStory(ctx, s.ID); e == nil {
		t.Fatal("delete succeeded")
	}
	if _, e = r.GetStory(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	versions, e := r.ListVersions(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(versions) != 1 {
		t.Fatal(versions)
	}
}
func TestSourceUpdateVersionBodyChangesTitleAndBody(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	v, e := r.AddVersion(ctx, NewVersion{StoryID: s.ID, Kind: "draft", Title: "Original Title", BodyMD: "# Original Body", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	updated, e := r.UpdateVersionBody(ctx, v.ID, "Revised Title", "# Revised Body\nNew content.")
	if e != nil {
		t.Fatal(e)
	}
	if updated.ID != v.ID {
		t.Fatal(updated)
	}
	if updated.Title != "Revised Title" {
		t.Fatal(updated)
	}
	if updated.BodyMD != "# Revised Body\nNew content." {
		t.Fatal(updated)
	}
	if updated.Kind != "draft" {
		t.Fatal(updated)
	}
	if updated.VersionNo != v.VersionNo {
		t.Fatal(updated)
	}
}
func TestSourceDeleteStoryRemovesTranscripts(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	v, e := r.CreateTranscript(ctx, NewTranscript{StoryID: s.ID, Title: "Draft notes", Body: "some content", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetTranscript(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	if e = r.DeleteStory(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetTranscript(ctx, v.ID); e == nil {
		t.Fatal("transcript retained")
	}
	list, e := r.ListTranscripts(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 0 {
		t.Fatal(list)
	}
}
func TestSourceDeleteParentReparentsChildrenAndRemovesAttachmentRows(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	ep, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	in := storyInput()
	in.ParentID = &ep.ID
	child, e := r.CreateStory(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	att, e := r.CreateAttachment(ctx, NewAttachment{StoryID: ep.ID, WorkspaceID: "ws", Filename: "design.html", Mime: "text/html", SizeBytes: 1, StoragePath: "product/attachments/" + ep.ID + "/x.html", Kind: "design", Source: "user", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.CreateAnnotation(ctx, NewAnnotation{AttachmentID: att.ID, StoryID: ep.ID, WorkspaceID: "ws", XPct: .5, YPct: .5, Body: "pin", AuthorID: "u"}); e != nil {
		t.Fatal(e)
	}
	if e = r.DeleteStory(ctx, ep.ID); e != nil {
		t.Fatal(e)
	}
	orphan, e := r.GetStory(ctx, child.ID)
	if e != nil {
		t.Fatal(e)
	}
	if orphan.ParentID != nil {
		t.Fatal(orphan)
	}
	got, e := r.GetAttachment(ctx, att.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got != nil {
		t.Fatal(got)
	}
	list, e := r.ListAnnotationsForAttachment(ctx, att.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 0 {
		t.Fatal(list)
	}
}
func TestSubsidiarySourceMissingRowsAndBestEffortParentUpdate(t *testing.T) {
	db, r := productFixture(t)
	ctx := context.Background()
	chat, e := r.CreateDiscoveryChat(ctx, NewDiscoveryChat{StoryID: "s"})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.SetDiscoveryChatSession(ctx, chat.ID, "session"); e != nil {
		t.Fatal(e)
	}
	got, e := r.GetDiscoveryChat(ctx, chat.ID)
	if e != nil || got == nil || got.SessionID == nil || *got.SessionID != "session" {
		t.Fatal(got, e)
	}
	if _, e = db.Writer.Exec(`CREATE TRIGGER block_chat_timestamp BEFORE UPDATE ON product_discovery_chats BEGIN SELECT RAISE(ABORT,'blocked'); END`); e != nil {
		t.Fatal(e)
	}
	msg, e := r.AddDiscoveryChatMessage(ctx, NewDiscoveryChatMessage{ChatID: chat.ID, Body: "kept"})
	if e != nil || msg.Body != "kept" {
		t.Fatal(msg, e)
	}
	if e = r.SetDiscoveryChatSession(ctx, "missing", "session"); e == nil {
		t.Fatal("missing chat accepted")
	}
	if _, e = r.SetDiscoveryChatStatus(ctx, "missing", "archived"); e == nil {
		t.Fatal("missing chat accepted")
	}
	if e = r.ArchiveRefinementThread(ctx, "missing"); e == nil {
		t.Fatal("missing thread accepted")
	}
	if v, e := r.GetRefinementThread(ctx, "missing"); e != nil || v != nil {
		t.Fatal(v, e)
	}
	if v, e := r.GetDiscoveryRunByProject(ctx, "missing"); e != nil || v != nil {
		t.Fatal(v, e)
	}
}
