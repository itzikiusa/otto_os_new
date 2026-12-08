package productrepo

import (
	"context"
	"reflect"
	"testing"
)

func addCase(t *testing.T, r *Repository, run, title string, idx int64) ProductTestcase {
	t.Helper()
	v, e := r.AddTestcase(context.Background(), NewTestcase{RunID: run, StoryID: "s", Title: title, Category: "happy", Priority: "medium", StepsJSON: "{}", OrderIdx: idx})
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceApproveRunTestcasesFlipsOnlyThatRunsDraftCases(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a, e := r.CreateTestcaseRun(ctx, "s", "u")
	if e != nil {
		t.Fatal(e)
	}
	b, e := r.CreateTestcaseRun(ctx, "s", "u")
	if e != nil {
		t.Fatal(e)
	}
	ac := addCase(t, r, a.ID, "TC-A1", 0)
	bc := addCase(t, r, b.ID, "TC-B1", 0)
	if e = r.ApproveRunTestcases(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	ac, e = r.GetTestcase(ctx, ac.ID)
	if e != nil {
		t.Fatal(e)
	}
	bc, e = r.GetTestcase(ctx, bc.ID)
	if e != nil {
		t.Fatal(e)
	}
	if ac.Status != "approved" {
		t.Fatal(ac)
	}
	if bc.Status != "draft" {
		t.Fatal(bc)
	}
}
func TestSourceListTestcasesForRunsGroupsCasesByRunInOrder(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a, e := r.CreateTestcaseRun(ctx, "s", "u")
	if e != nil {
		t.Fatal(e)
	}
	b, e := r.CreateTestcaseRun(ctx, "s", "u")
	if e != nil {
		t.Fatal(e)
	}
	empty, e := r.CreateTestcaseRun(ctx, "s", "u")
	if e != nil {
		t.Fatal(e)
	}
	addCase(t, r, a.ID, "A2", 1)
	addCase(t, r, b.ID, "B1", 0)
	addCase(t, r, a.ID, "A1", 0)
	ids := []string{a.ID, b.ID, empty.ID}
	groups, e := r.ListTestcasesForRuns(ctx, ids)
	if e != nil {
		t.Fatal(e)
	}
	titles := func(id string) []string {
		out := []string{}
		for _, c := range groups[id] {
			out = append(out, c.Title)
		}
		return out
	}
	if !reflect.DeepEqual(titles(a.ID), []string{"A1", "A2"}) {
		t.Fatal(groups)
	}
	if !reflect.DeepEqual(titles(b.ID), []string{"B1"}) {
		t.Fatal(groups)
	}
	if _, ok := groups[empty.ID]; ok {
		t.Fatal(groups)
	}
	for _, id := range ids {
		rows, e := r.ListTestcases(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		single := []string{}
		for _, c := range rows {
			single = append(single, c.Title)
		}
		if !reflect.DeepEqual(titles(id), single) {
			t.Fatal(groups, rows)
		}
	}
	groups, e = r.ListTestcasesForRuns(ctx, nil)
	if e != nil || len(groups) != 0 {
		t.Fatal(groups, e)
	}
}
func TestSourceListLearningsActiveOnlyExcludesInactive(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a, e := r.CreateLearning(ctx, NewLearning{WorkspaceID: "one", Kind: "pattern", Title: "Good pattern", Body: "Do this", RefsJSON: "[]", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	b, e := r.CreateLearning(ctx, NewLearning{WorkspaceID: "two", Kind: "avoid", Title: "Bad pattern", Body: "Don't do this", RefsJSON: "[]", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.UpdateLearning(ctx, b.ID, LearningPatch{Active: ptr(false)}); e != nil {
		t.Fatal(e)
	}
	active, e := r.ListLearnings(ctx, true)
	if e != nil {
		t.Fatal(e)
	}
	all, e := r.ListLearnings(ctx, false)
	if e != nil {
		t.Fatal(e)
	}
	if len(active) != 1 {
		t.Fatal(active)
	}
	if active[0].ID != a.ID {
		t.Fatal(active)
	}
	if len(all) != 2 {
		t.Fatal(all)
	}
}
func TestCaseBulkSourceGuardsRollbackAndDuplicateIDs(t *testing.T) {
	db, r := productFixture(t)
	ctx := context.Background()
	a := addCase(t, r, "run", "a", 9)
	b := addCase(t, r, "other", "b", 9)
	c := addCase(t, r, "run", "c", 9)
	if _, e := r.UpdateTestcase(ctx, c.ID, TestcasePatch{Status: ptr("rejected"), ReviewNote: ptr(ptr("keep"))}); e != nil {
		t.Fatal(e)
	}
	n, e := r.BulkApproveTestcases(ctx, "run", []string{a.ID, a.ID, b.ID, c.ID, "missing"})
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	if e = r.ReorderTestcases(ctx, "run", []string{a.ID, b.ID, a.ID, c.ID}); e != nil {
		t.Fatal(e)
	}
	a, e = r.GetTestcase(ctx, a.ID)
	if e != nil || a.OrderIdx != 2 {
		t.Fatal(a, e)
	}
	b, e = r.GetTestcase(ctx, b.ID)
	if e != nil || b.OrderIdx != 9 || b.Status != "draft" {
		t.Fatal(b, e)
	}
	c, e = r.GetTestcase(ctx, c.ID)
	if e != nil || c.OrderIdx != 3 || c.Status != "rejected" || c.ReviewNote == nil {
		t.Fatal(c, e)
	}
	if _, e = db.Writer.Exec(`CREATE TRIGGER block_case_update BEFORE UPDATE ON product_testcases WHEN NEW.id='` + c.ID + `' BEGIN SELECT RAISE(ABORT,'blocked'); END`); e != nil {
		t.Fatal(e)
	}
	if e = r.ReorderTestcases(ctx, "run", []string{a.ID, c.ID}); e == nil {
		t.Fatal("late failure accepted")
	}
	a, e = r.GetTestcase(ctx, a.ID)
	if e != nil || a.OrderIdx != 2 {
		t.Fatal(a, e)
	}
	count, e := r.CountTestcasesForStory(ctx, "s")
	if e != nil || count != 3 {
		t.Fatal(count, e)
	}
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = "absent"
	}
	ids[500] = "run"
	groups, e := r.ListTestcasesForRuns(ctx, ids)
	if e != nil || len(groups["run"]) != 2 {
		t.Fatal(groups, e)
	}
}
