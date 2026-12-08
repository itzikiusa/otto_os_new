package productrepo

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestSourceAddVersionAutoIncrementsVersionNo(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	v1, e := r.AddVersion(ctx, NewVersion{StoryID: s.ID, Kind: "source", Title: "v1", BodyMD: "# v1", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	v2, e := r.AddVersion(ctx, NewVersion{StoryID: s.ID, Kind: "suggested", Title: "v2", BodyMD: "# v2", ChangeNotes: ptr("improved"), CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	if v1.VersionNo != 1 {
		t.Fatal(v1)
	}
	if v2.VersionNo != 2 {
		t.Fatal(v2)
	}
}
func TestSourceVersionListsShipSlimRawJSON(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	add := func(kind string, raw *string) ProductStoryVersion {
		t.Helper()
		v, e := r.AddVersion(ctx, NewVersion{StoryID: s.ID, Kind: kind, Title: "t", BodyMD: "the body", RawJSON: raw, CreatedBy: "user"})
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	big := `{"id":"1","body_storage":"<p>huge</p>","version":7,"title":"t"}`
	src := add("source", &big)
	add("suggested", ptr("not json"))
	add("suggested", ptr(`{"key":"PROJ-1"}`))
	n, e := r.SyncedPageVersion(ctx, s.ID)
	if e != nil || n == nil || *n != 7 {
		t.Fatal(n, e)
	}
	add("published", ptr(`{"version":8}`))
	list, e := r.ListVersions(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 4 {
		t.Fatal(list)
	}
	count, e := r.CountVersions(ctx, s.ID)
	if e != nil || count != 4 {
		t.Fatal(count, e)
	}
	if list[0].RawJSON == nil || *list[0].RawJSON != `{"version":8}` || list[1].RawJSON != nil || list[2].RawJSON != nil || list[3].RawJSON == nil || *list[3].RawJSON != `{"version":7}` {
		t.Fatal(list)
	}
	for _, v := range list {
		if v.BodyMD != "" {
			t.Fatal(v)
		}
	}
	n, e = r.SyncedPageVersion(ctx, s.ID)
	if e != nil || n == nil || *n != 8 {
		t.Fatal(n, e)
	}
	latest, e := r.LatestSourceVersion(ctx, s.ID)
	if e != nil || latest == nil {
		t.Fatal(latest, e)
	}
	if latest.ID != src.ID {
		t.Fatal(latest)
	}
	if latest.BodyMD != "the body" {
		t.Fatal(latest)
	}
	if latest.RawJSON == nil || *latest.RawJSON != `{"version":7}` {
		t.Fatal(latest)
	}
	full, e := r.GetVersion(ctx, src.ID)
	if e != nil || full.RawJSON == nil || *full.RawJSON != big {
		t.Fatal(full, e)
	}
}
func TestSourceRevisionSummaryBackfillAndUpdatesPreserveSlimSemantics(t *testing.T) {
	db, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`DROP TRIGGER product_revision_summary_insert; DROP TRIGGER product_revision_summary_update; DROP TABLE product_revision_summaries;`); e != nil {
		t.Fatal(e)
	}
	var ids []string
	for _, raw := range []*string{ptr(`{"version":1.5}`), ptr(`{"version":"9"}`), ptr("bad JSON"), nil} {
		v, e := r.AddVersion(ctx, NewVersion{StoryID: s.ID, Kind: "source", Title: "Title", BodyMD: strings.Repeat("large body", 1000), RawJSON: raw, CreatedBy: "user"})
		if e != nil {
			t.Fatal(e)
		}
		ids = append(ids, v.ID)
	}
	migration, e := os.ReadFile("../state/migrations/0167_product_revision_summaries.sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(string(migration)); e != nil {
		t.Fatal(e)
	}
	v, e := r.ListVersions(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(v) != 4 {
		t.Fatal(v)
	}
	if v[3].RawJSON == nil || *v[3].RawJSON != `{"version":1.5}` {
		t.Fatal(v)
	}
	for _, r := range v[:3] {
		if r.RawJSON != nil {
			t.Fatal(r)
		}
	}
	for _, r := range v {
		if r.BodyMD != "" {
			t.Fatal(r)
		}
	}
	if _, e = db.Writer.Exec(`UPDATE product_story_versions SET title='Changed',raw_json='{"version":7}' WHERE id=?`, ids[3]); e != nil {
		t.Fatal(e)
	}
	v, e = r.ListVersions(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if v[0].Title != "Changed" {
		t.Fatal(v)
	}
	if v[0].RawJSON == nil || *v[0].RawJSON != `{"version":7}` {
		t.Fatal(v)
	}
	if _, e = db.Writer.Exec(`DELETE FROM product_story_versions WHERE id=?`, ids[3]); e != nil {
		t.Fatal(e)
	}
	v, e = r.ListVersions(ctx, s.ID)
	if e != nil || len(v) != 3 {
		t.Fatal(v, e)
	}
}
func TestVersionConcurrentAllocationAndKindProjection(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := r.AddVersion(ctx, NewVersion{StoryID: s.ID, Kind: "plan", Title: "plan", BodyMD: "full", CreatedBy: "user"})
			errs <- e
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	v, e := r.ListVersions(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	for i, x := range v {
		if x.VersionNo != int64(12-i) {
			t.Fatal(v)
		}
	}
	p, e := r.LatestPlanVersion(ctx, s.ID)
	if e != nil || p == nil || p.VersionNo != 12 || p.BodyMD != "full" {
		t.Fatal(p, e)
	}
	p, e = r.LatestVersionOfKind(ctx, s.ID, "missing")
	if e != nil || p != nil {
		t.Fatal(p, e)
	}
	for _, bad := range []string{"bad JSON", `{"version":"9"}`, `{"version":1.5}`} {
		_, e := r.AddVersion(ctx, NewVersion{StoryID: s.ID, Kind: "published", RawJSON: &bad})
		if e != nil {
			t.Fatal(e)
		}
		n, e := r.SyncedPageVersion(ctx, s.ID)
		if e != nil {
			t.Fatal(e)
		}
		if bad == `{"version":"9"}` && (n == nil || *n != 9) {
			t.Fatal(fmt.Sprint(n))
		}
	}
}
