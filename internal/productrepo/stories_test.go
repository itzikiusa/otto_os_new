package productrepo

import (
	"context"
	"testing"
)

func storyInput() NewStory {
	return NewStory{WorkspaceID: "ws", SourceKind: "jira", AccountID: "account", SourceKey: "PROJ-1", Title: "My Story", URL: "https://example.com", IssueType: ptr("Story"), Stage: "imported", TreeKind: "story", CreatedBy: "user"}
}
func ptr[T any](v T) *T { return &v }
func TestSourceCreateAndGetStoryRoundTripsAllFields(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	if s.WorkspaceID != "ws" {
		t.Fatal(s)
	}
	if s.SourceKind != "jira" {
		t.Fatal(s)
	}
	if s.SourceKey != "PROJ-1" {
		t.Fatal(s)
	}
	if s.Title != "My Story" {
		t.Fatal(s)
	}
	if s.URL != "https://example.com" {
		t.Fatal(s)
	}
	if s.IssueType == nil || *s.IssueType != "Story" {
		t.Fatal(s)
	}
	if s.Stage != "imported" {
		t.Fatal(s)
	}
	if s.WatchEnabled {
		t.Fatal(s)
	}
	if s.WatchCadenceMin != 15 {
		t.Fatal(s)
	}
	if s.WatchCursor != nil {
		t.Fatal(s)
	}
	got, e := r.GetStory(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got.ID != s.ID {
		t.Fatal(got)
	}
	if got.Title != s.Title {
		t.Fatal(got)
	}
}
func TestSourceListStoriesIsGlobalAcrossWorkspaces(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	for _, ws := range []string{"one", "one", "two"} {
		s := storyInput()
		s.WorkspaceID = ws
		if _, e := r.CreateStory(ctx, s); e != nil {
			t.Fatal(e)
		}
	}
	all, e := r.ListStories(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if len(all) != 3 {
		t.Fatal(all)
	}
}
func TestSourceCreateStoryDefaultsToTopLevelStory(t *testing.T) {
	_, r := productFixture(t)
	s, e := r.CreateStory(context.Background(), storyInput())
	if e != nil {
		t.Fatal(e)
	}
	if s.ParentID != nil {
		t.Fatal(s)
	}
	if s.TreeKind != "story" {
		t.Fatal(s)
	}
	if s.Folder != "" {
		t.Fatal(s)
	}
}
func TestSourceUpdateStorySetsTagsAndGetStoryReturnsThem(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	if s.Tags != "" {
		t.Fatal(s)
	}
	v, e := r.UpdateStory(ctx, s.ID, StoryPatch{Tags: ptr("auth,payments,mvp")})
	if e != nil {
		t.Fatal(e)
	}
	if v.Tags != "auth,payments,mvp" {
		t.Fatal(v)
	}
	v, e = r.GetStory(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if v.Tags != "auth,payments,mvp" {
		t.Fatal(v)
	}
	v, e = r.UpdateStory(ctx, s.ID, StoryPatch{Stage: ptr("review")})
	if e != nil {
		t.Fatal(e)
	}
	if v.Tags != "auth,payments,mvp" {
		t.Fatal(v)
	}
	if v.Stage != "review" {
		t.Fatal(v)
	}
	v, e = r.UpdateStory(ctx, s.ID, StoryPatch{Tags: ptr("")})
	if e != nil {
		t.Fatal(e)
	}
	if v.Tags != "" {
		t.Fatal(v)
	}
}
func TestSourceChildrenAreFiledUnderTheirEpicAndPatchable(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a := storyInput()
	a.TreeKind = "epic"
	ep, e := r.CreateStory(ctx, a)
	if e != nil {
		t.Fatal(e)
	}
	if ep.TreeKind != "epic" {
		t.Fatal(ep)
	}
	a = storyInput()
	a.ParentID = &ep.ID
	a.TreeKind = "doc"
	a.Folder = "Design"
	child, e := r.CreateStory(ctx, a)
	if e != nil {
		t.Fatal(e)
	}
	if child.ParentID == nil || *child.ParentID != ep.ID {
		t.Fatal(child)
	}
	if child.Folder != "Design" {
		t.Fatal(child)
	}
	kids, e := r.GetChildren(ctx, ep.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(kids) != 1 {
		t.Fatal(kids)
	}
	if kids[0].ID != child.ID {
		t.Fatal(kids)
	}
	moved, e := r.UpdateStory(ctx, child.ID, StoryPatch{Folder: ptr("PO")})
	if e != nil {
		t.Fatal(e)
	}
	if moved.Folder != "PO" {
		t.Fatal(moved)
	}
	if moved.ParentID == nil || *moved.ParentID != ep.ID {
		t.Fatal(moved)
	}
	var cleared *string
	v, e := r.UpdateStory(ctx, child.ID, StoryPatch{ParentID: &cleared})
	if e != nil {
		t.Fatal(e)
	}
	if v.ParentID != nil {
		t.Fatal(v)
	}
	kids, e = r.GetChildren(ctx, ep.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(kids) != 0 {
		t.Fatal(kids)
	}
}
func TestStoryExactWatchPredicateAndTriState(t *testing.T) {
	db, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`UPDATE product_stories SET watch_enabled=2 WHERE id=?`, s.ID); e != nil {
		t.Fatal(e)
	}
	watching, e := r.ListWatching(ctx)
	if e != nil || len(watching) != 0 {
		t.Fatal(watching, e)
	}
	var clear *string
	v, e := r.UpdateStory(ctx, s.ID, StoryPatch{IssueType: &clear, CWD: ptr(ptr("/owned")), WatchEnabled: ptr(true), WatchCadenceMin: ptr(int64(-4))})
	if e != nil {
		t.Fatal(e)
	}
	if v.IssueType != nil || v.CWD == nil || *v.CWD != "/owned" || v.WatchCadenceMin != -4 {
		t.Fatal(v)
	}
	watching, e = r.ListWatching(ctx)
	if e != nil || len(watching) != 1 {
		t.Fatal(watching, e)
	}
}
func TestStoryDeleteLateFailureRollsBackEveryStepAndReparent(t *testing.T) {
	db, r := productFixture(t)
	ctx := context.Background()
	parent, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	in := storyInput()
	in.ParentID = &parent.ID
	child, e := r.CreateStory(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`INSERT INTO product_notes(id,story_id,body,author_id,created_at,updated_at) VALUES('note',?,'kept','user','2026-10-01T00:00:00Z','2026-10-01T00:00:00Z')`, parent.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`CREATE TRIGGER block_story_delete BEFORE DELETE ON product_stories BEGIN SELECT RAISE(ABORT,'blocked'); END`); e != nil {
		t.Fatal(e)
	}
	if e = r.DeleteStory(ctx, parent.ID); e == nil {
		t.Fatal("late failure accepted")
	}
	var n int
	if e = db.Reader.QueryRow(`SELECT count(*) FROM product_notes WHERE id='note'`).Scan(&n); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	c, e := r.GetStory(ctx, child.ID)
	if e != nil || c.ParentID == nil || *c.ParentID != parent.ID {
		t.Fatal(c, e)
	}
	if _, e = db.Writer.Exec(`DROP TRIGGER block_story_delete`); e != nil {
		t.Fatal(e)
	}
	if e = r.DeleteStory(ctx, parent.ID); e != nil {
		t.Fatal(e)
	}
	c, e = r.GetStory(ctx, child.ID)
	if e != nil || c.ParentID != nil {
		t.Fatal(c, e)
	}
	if _, e = r.GetStory(ctx, parent.ID); e == nil {
		t.Fatal("parent retained")
	}
	if e = r.DeleteStory(ctx, "missing"); e != nil {
		t.Fatal(e)
	}
}
