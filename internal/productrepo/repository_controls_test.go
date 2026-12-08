package productrepo

import (
	"context"
	"errors"
	"otto/internal/core"
	"testing"
)

func TestRepositoryCoverageSwarmLinkOptionalSourceFilterAndLatestLegacyRow(t *testing.T) {
	db, r := productFixture(t)
	ctx := context.Background()
	v, e := r.SwarmLinkForStory(ctx, "s")
	if e != nil || v != nil {
		t.Fatal(v, e)
	}
	// The source query explicitly orders legacy duplicates. Ordinary production
	// state retains its unique story index; this is a private pre-index fixture.
	if _, e = db.Writer.Exec(`DROP INDEX idx_swarm_projects_story_unique`); e != nil {
		t.Fatal(e)
	}
	for _, row := range [][4]string{{"old", "s", "Old", "2026-10-01T00:00:00Z"}, {"new", "s", "New", "2026-10-02T00:00:00Z"}, {"foreign", "other", "Other", "2026-10-03T00:00:00Z"}} {
		if _, e = db.Writer.Exec(`INSERT INTO swarm_projects(id,swarm_id,workspace_id,name,created_by,created_at,updated_at,story_id) VALUES(?,'swarm','ws',?,'u',?,?,?)`, row[0], row[2], row[3], row[3], row[1]); e != nil {
			t.Fatal(e)
		}
	}
	v, e = r.SwarmLinkForStory(ctx, "s")
	if e != nil || v == nil || v.ProjectID != "new" || v.SwarmID != "swarm" || v.ProjectName != "New" {
		t.Fatal(v, e)
	}
}
func TestRepositoryCoverageTestcaseRunLinksPreserveAndMissing(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	run, e := r.CreateTestcaseRun(ctx, "s", "u")
	if e != nil {
		t.Fatal(e)
	}
	changed, e := r.SetTestcaseRun(ctx, run.ID, ptr("published"), ptr("page"), ptr("https://example.invalid/page"))
	if e != nil || changed.Status != "published" || changed.ConfluencePageID == nil || *changed.ConfluencePageID != "page" || changed.ConfluenceURL == nil || *changed.ConfluenceURL != "https://example.invalid/page" {
		t.Fatal(changed, e)
	}
	kept, e := r.SetTestcaseRun(ctx, run.ID, nil, nil, nil)
	if e != nil || kept.Status != changed.Status || kept.ConfluencePageID == nil || *kept.ConfluencePageID != *changed.ConfluencePageID || kept.ConfluenceURL == nil || *kept.ConfluenceURL != *changed.ConfluenceURL {
		t.Fatal(kept, e)
	}
	blank, e := r.SetTestcaseRun(ctx, run.ID, ptr(""), ptr(""), ptr(""))
	if e != nil || blank.Status != "" || blank.ConfluencePageID == nil || *blank.ConfluencePageID != "" || blank.ConfluenceURL == nil || *blank.ConfluenceURL != "" {
		t.Fatal(blank, e)
	}
	list, e := r.ListTestcaseRuns(ctx, "s")
	if e != nil || len(list) != 1 || list[0].ID != run.ID {
		t.Fatal(list, e)
	}
	list, e = r.ListTestcaseRuns(ctx, "missing")
	if e != nil || list == nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	_, e = r.SetTestcaseRun(ctx, "missing", nil, nil, nil)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.NotFound {
		t.Fatal(e)
	}
}
func TestRepositoryCoverageDeleteLearningOnlyTargetAndAbsentSuccess(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a, e := r.CreateLearning(ctx, NewLearning{WorkspaceID: "one", Title: "target"})
	if e != nil {
		t.Fatal(e)
	}
	b, e := r.CreateLearning(ctx, NewLearning{WorkspaceID: "two", Title: "kept"})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.DeleteLearning(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	_, e = r.GetLearning(ctx, a.ID)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.NotFound {
		t.Fatal(e)
	}
	got, e := r.GetLearning(ctx, b.ID)
	if e != nil || got.Title != "kept" {
		t.Fatal(got, e)
	}
	if e = r.DeleteLearning(ctx, "missing"); e != nil {
		t.Fatal(e)
	}
	list, e := r.ListLearnings(ctx, false)
	if e != nil || len(list) != 1 || list[0].ID != b.ID {
		t.Fatal(list, e)
	}
}
