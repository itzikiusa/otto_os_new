package product

import (
	"context"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"strings"
	"testing"
)

func serviceFixture(t *testing.T) (*productrepo.Repository, *Service) {
	t.Helper()
	db, e := featureTemplate.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	for _, id := range []string{"owner", "stranger", "root"} {
		if _, e = db.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES(?,?,'hash',?,0,'2026-10-01T00:00:00Z')`, id, id, id); e != nil {
			t.Fatal(e)
		}
	}
	repo := productrepo.New(db)
	svc, e := NewService(repo, issues.NewRepository(db), secrets.NewFileStore(t.TempDir()))
	if e != nil {
		t.Fatal(e)
	}
	return repo, svc
}
func ptr[T any](v T) *T { return &v }
func TestSourceCreateDraftMakesDraftStoryAndVersion(t *testing.T) {
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	d, e := svc.CreateDraft(ctx, "ws", "user", ptr("My Draft RFC"))
	if e != nil {
		t.Fatal(e)
	}
	if d.Story.SourceKind != "draft" {
		t.Fatal(d)
	}
	if d.Story.Stage != "draft" {
		t.Fatal(d)
	}
	if d.Story.Title != "My Draft RFC" {
		t.Fatal(d)
	}
	if d.Story.SourceKey != "" {
		t.Fatal(d)
	}
	if d.Counts.Versions != 1 {
		t.Fatal(d)
	}
	if d.Source == nil {
		t.Fatal("new draft exposes editable revision")
	}
	if d.Source.Kind != "draft" {
		t.Fatal(d)
	}
	if d.Source.Title != "My Draft RFC" {
		t.Fatal(d)
	}
	if d.Source.BodyMD != "" {
		t.Fatal(d)
	}
	events, e := repo.ListEvents(ctx, d.Story.ID, ptr("source"))
	if e != nil {
		t.Fatal(e)
	}
	if len(events) != 1 {
		t.Fatal(events)
	}
	if events[0].Kind != "draft_created" {
		t.Fatal(events)
	}
}
func TestSourceUpdateDraftBodyEditsInPlaceAndSyncsTitle(t *testing.T) {
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	d, e := svc.CreateDraft(ctx, "ws", "user", ptr("Initial Title"))
	if e != nil {
		t.Fatal(e)
	}
	if d.Counts.Versions != 1 {
		t.Fatal(d)
	}
	next, e := svc.UpdateDraftBody(ctx, d.Story.ID, "Updated Title", "# New body\n\nSome content.", "user")
	if e != nil {
		t.Fatal(e)
	}
	if next.Counts.Versions != 1 {
		t.Fatal(next)
	}
	if next.Story.Title != "Updated Title" {
		t.Fatal(next)
	}
	if next.Source == nil {
		t.Fatal("saved draft detail includes body")
	}
	if next.Source.Kind != "draft" {
		t.Fatal(next)
	}
	if next.Source.BodyMD != "# New body\n\nSome content." {
		t.Fatal(next)
	}
	if _, e = repo.AddVersion(ctx, productrepo.NewVersion{StoryID: d.Story.ID, Kind: "suggested", Title: "Suggested", BodyMD: "Unapplied suggestion", CreatedBy: "user"}); e != nil {
		t.Fatal(e)
	}
	reopened, e := svc.StoryDetail(ctx, d.Story.ID)
	if e != nil || reopened.Source == nil {
		t.Fatal(reopened, e)
	}
	if reopened.Source.ID != next.Source.ID {
		t.Fatal(reopened)
	}
	if reopened.Source.BodyMD != next.Source.BodyMD {
		t.Fatal(reopened)
	}
	versions, e := repo.ListVersions(ctx, d.Story.ID)
	if e != nil {
		t.Fatal(e)
	}
	var id string
	for _, v := range versions {
		if v.Kind == "draft" {
			id = v.ID
		}
	}
	full, e := repo.GetVersion(ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(full.BodyMD, "Some content.") {
		t.Fatal(full)
	}
}
func TestDraftTreeBoundaryAndPublicationSnapshot(t *testing.T) {
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	ep, e := svc.CreateDraftInTree(ctx, "one", "user", nil, "epic", nil, " \u2003 Root \t")
	if e != nil || ep.Story.Title != "Untitled draft" || ep.Story.Folder != "Root" {
		t.Fatal(ep, e)
	}
	child, e := svc.CreateChild(ctx, ep.Story.ID, "user", ptr("Child"), "doc", " Design ")
	if e != nil || child.Story.WorkspaceID != "one" || child.Story.ParentID == nil || *child.Story.ParentID != ep.Story.ID || child.Story.Folder != "Design" {
		t.Fatal(child, e)
	}
	if _, e = svc.CreateChild(ctx, ep.Story.ID, "user", nil, "epic", ""); e == nil {
		t.Fatal("nested epic accepted")
	}
	if _, e = svc.CreateChild(ctx, child.Story.ID, "user", nil, "doc", ""); e == nil {
		t.Fatal("grandchild accepted")
	}
	if e = svc.ValidateParent(ctx, ep.Story.ID, &ep.Story.ID); e == nil {
		t.Fatal("self accepted")
	}
	if e = svc.ValidateParent(ctx, child.Story.ID, nil); e == nil {
		t.Fatal("child parent accepted")
	}
	other, e := svc.CreateDraft(ctx, "two", "user", nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.ValidateParent(ctx, other.Story.ID, &ep.Story.ID); e == nil {
		t.Fatal("moving parent with children accepted")
	}
	suggested, e := repo.AddVersion(ctx, productrepo.NewVersion{StoryID: child.Story.ID, Kind: "suggested", Title: "Suggestion", BodyMD: "captured"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = svc.UpdateDraftBody(ctx, child.Story.ID, "Changed", "newer draft", "user"); e != nil {
		t.Fatal(e)
	}
	story, body, reviewed, e := svc.PublicationSnapshot(ctx, child.Story.ID)
	if e != nil || story.Title != "Changed" || body != "captured" || reviewed.VersionID == nil || *reviewed.VersionID != suggested.ID || reviewed.Title != "Changed" {
		t.Fatal(story, body, reviewed, e)
	}
	if _, _, e = svc.reviewedPublication(ctx, child.Story.ID, &reviewed); e != nil {
		t.Fatal(e)
	}
	if _, e = repo.UpdateVersionBody(ctx, suggested.ID, "Suggestion", "edited same row"); e != nil {
		t.Fatal(e)
	}
	if _, _, e = svc.reviewedPublication(ctx, child.Story.ID, &reviewed); e == nil {
		t.Fatal("stale mutable version accepted")
	}
	if _, _, e = svc.reviewedPublication(ctx, child.Story.ID, nil); e == nil {
		t.Fatal("missing review accepted")
	}
}
