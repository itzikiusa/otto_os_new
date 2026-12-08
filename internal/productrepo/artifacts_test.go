package productrepo

import (
	"context"
	"errors"
	"math"
	"otto/internal/core"
	"testing"
)

func TestSourceAttachmentCreateGetListUpdateDeleteRoundtrip(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a, e := r.CreateAttachment(ctx, NewAttachment{StoryID: "s1", WorkspaceID: "w1", Filename: "x.png", Mime: "image/png", SizeBytes: 10, StoragePath: "product/attachments/s1/a1.png", Kind: "image", Source: "user", CreatedBy: "u1"})
	if e != nil {
		t.Fatal(e)
	}
	got, e := r.GetAttachment(ctx, a.ID)
	if e != nil || got == nil {
		t.Fatal(got, e)
	}
	if got.Filename != "x.png" {
		t.Fatal(got)
	}
	list, e := r.ListAttachmentsForStory(ctx, "s1")
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 {
		t.Fatal(list)
	}
	upd, e := r.UpdateAttachment(ctx, a.ID, AttachmentPatch{Kind: ptr("mockup")})
	if e != nil {
		t.Fatal(e)
	}
	if upd.Kind != "mockup" {
		t.Fatal(upd)
	}
	if e = r.DeleteAttachment(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	got, e = r.GetAttachment(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got != nil {
		t.Fatal(got)
	}
}
func TestSourceAnnotationCreateListUpdateDeleteRoundtrip(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a, e := r.CreateAnnotation(ctx, NewAnnotation{AttachmentID: "att1", StoryID: "s1", WorkspaceID: "w1", XPct: .25, YPct: .75, Body: "Fix this button", AuthorID: "u1"})
	if e != nil {
		t.Fatal(e)
	}
	if math.Abs(a.XPct-.25) >= math.Nextafter(1, 2)-1 {
		t.Fatal(a)
	}
	if math.Abs(a.YPct-.75) >= math.Nextafter(1, 2)-1 {
		t.Fatal(a)
	}
	if a.Resolved {
		t.Fatal(a)
	}
	list, e := r.ListAnnotationsForAttachment(ctx, "att1")
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 {
		t.Fatal(list)
	}
	if list[0].ID != a.ID {
		t.Fatal(list)
	}
	v, e := r.UpdateAnnotation(ctx, a.ID, AnnotationPatch{Body: ptr("Updated note"), Resolved: ptr(true)})
	if e != nil {
		t.Fatal(e)
	}
	if v.Body != "Updated note" {
		t.Fatal(v)
	}
	if !v.Resolved {
		t.Fatal(v)
	}
	if e = r.DeleteAnnotation(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.GetAnnotation(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got != nil {
		t.Fatal(got)
	}
}
func TestAttachmentPublicationCASRevisionAndConditionalPath(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a, e := r.CreateAttachment(ctx, NewAttachment{StoryID: "s", WorkspaceID: "w", Filename: "a", StoragePath: "old", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	v, e := r.PublishAttachmentContent(ctx, a, "new", 4, "sha", true, ptr("{}"))
	if e != nil || v.StoragePath != "new" || v.SHA256 == nil || *v.SHA256 != "sha" || !v.UpdatedAt.After(a.UpdatedAt) {
		t.Fatal(v, e)
	}
	_, e = r.PublishAttachmentContent(ctx, a, "stale", 5, "bad", true, nil)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict || ce.Detail != "attachment changed or was deleted; reload before saving" {
		t.Fatal(e)
	}
	v, e = r.PublishAttachmentContent(ctx, a, "unconditional", 6, "next", false, nil)
	if e != nil || v.StoragePath != "unconditional" || v.MetaJSON != nil {
		t.Fatal(v, e)
	}
	if _, e = r.UpdateAttachment(ctx, "absent", AttachmentPatch{}); !errors.As(e, &ce) || ce.Kind != core.NotFound || ce.Detail != "attachment absent" {
		t.Fatal(e)
	}
}
