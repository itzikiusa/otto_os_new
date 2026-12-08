package productrepo

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/state"
	"testing"
)

func productFixture(t *testing.T) (*state.Store, *Repository) {
	t.Helper()
	db, e := featureTemplate.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	return db, New(db)
}
func TestActualProductStoryAllSourceFieldsAndMissingIdentity(t *testing.T) {
	db, r := productFixture(t)
	ctx := context.Background()
	_, e := db.Writer.Exec(`INSERT INTO product_stories(id,workspace_id,source_kind,account_id,source_key,title,url,issue_type,stage,cwd,watch_enabled,watch_cadence_min,watch_cursor,confluence_tests_page_id,confluence_tests_url,tags,parent_id,tree_kind,folder,created_by,created_at,updated_at) VALUES('story','ws','jira','account','PROJ-1','Implement change','https://example.invalid/1','Bug','analyzed','/owned',2,17,'cursor','page','https://example.invalid/test','','parent','story','Design','user','2026-10-01T01:02:03Z','2026-10-02T01:02:03Z')`)
	if e != nil {
		t.Fatal(e)
	}
	s, e := r.GetStory(ctx, "story")
	if e != nil {
		t.Fatal(e)
	}
	if s.ID != "story" || s.WorkspaceID != "ws" || s.SourceKind != "jira" || s.AccountID != "account" || s.SourceKey != "PROJ-1" || s.Title != "Implement change" || s.URL != "https://example.invalid/1" || s.IssueType == nil || *s.IssueType != "Bug" || s.Stage != "analyzed" || s.CWD == nil || *s.CWD != "/owned" || !s.WatchEnabled || s.WatchCadenceMin != 17 || s.WatchCursor == nil || *s.WatchCursor != "cursor" || s.ConfluenceTestsPageID == nil || *s.ConfluenceTestsPageID != "page" || s.ConfluenceTestsURL == nil || *s.ConfluenceTestsURL != "https://example.invalid/test" || s.Tags != "" || s.ParentID == nil || *s.ParentID != "parent" || s.TreeKind != "story" || s.Folder != "Design" || s.CreatedBy != "user" || s.CreatedAt.RFC3339() != "2026-10-01T01:02:03+00:00" || s.UpdatedAt.RFC3339() != "2026-10-02T01:02:03+00:00" {
		t.Fatal(s)
	}
	if !r.UsesStore(db) {
		t.Fatal("different source store")
	}
	_, e = r.GetStory(ctx, "missing")
	var p core.Error
	if !errors.As(e, &p) || p.Kind != core.NotFound {
		t.Fatal(e)
	}
}
func TestActualProductTestcaseRunAndOrderedCaseReads(t *testing.T) {
	db, r := productFixture(t)
	ctx := context.Background()
	if _, e := db.Writer.Exec(`INSERT INTO product_testcase_runs(id,story_id,status,confluence_page_id,confluence_url,created_by,created_at) VALUES('run','story','published','page','https://example.invalid/test','user','2026-10-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	run, e := r.GetTestcaseRun(ctx, "run")
	if e != nil || run.ID != "run" || run.StoryID != "story" || run.Status != "published" || run.ConfluencePageID == nil || *run.ConfluencePageID != "page" || run.ConfluenceURL == nil || *run.ConfluenceURL != "https://example.invalid/test" || run.CreatedBy != "user" {
		t.Fatal(run, e)
	}
	if _, e = db.Writer.Exec(`INSERT INTO product_testcases(id,run_id,story_id,title,category,priority,steps_json,status,review_note,order_idx,created_at,updated_at) VALUES('later','run','story','Later','edge','high','{}','failed','note',2,'2026-10-01T00:00:00Z','2026-10-02T00:00:00Z'),('first','run','story','First','happy','medium','{"steps":[]}','approved',NULL,1,'2026-10-01T00:00:00Z','2026-10-01T00:00:00Z'),('other','different','story','Other','error','low','{}','draft',NULL,0,'2026-10-01T00:00:00Z','2026-10-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	cases, e := r.ListTestcases(ctx, "run")
	if e != nil || len(cases) != 2 || cases[0].ID != "first" || cases[1].ID != "later" || cases[1].RunID != "run" || cases[1].StoryID != "story" || cases[1].Title != "Later" || cases[1].Category != "edge" || cases[1].Priority != "high" || cases[1].StepsJSON != "{}" || cases[1].Status != "failed" || cases[1].ReviewNote == nil || *cases[1].ReviewNote != "note" || cases[1].OrderIdx != 2 {
		t.Fatal(cases, e)
	}
	cases, e = r.ListTestcases(ctx, "absent")
	if e != nil || cases == nil || len(cases) != 0 {
		t.Fatal(cases, e)
	}
	if _, e = db.Writer.Exec(`UPDATE product_testcases SET created_at='invalid' WHERE id='later'`); e != nil {
		t.Fatal(e)
	}
	if _, e = r.ListTestcases(ctx, "run"); e == nil {
		t.Fatal("corrupt source timestamp accepted")
	}
}
