package product

import (
	"context"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestGeneratedTestcasesSerdeRequiredDefaultsAndPositionalValue(t *testing.T) {
	p, ok := extractGeneratedTestcases(`{"testcases":[{"title":"A","category":"not-an-enum"},["B","edge"]]}`)
	if !ok || len(p.Testcases) != 2 || p.Testcases[0].Priority != "medium" || p.Testcases[1].Priority != "medium" || len(p.Testcases[1].Steps) != 0 {
		t.Fatalf("source defaults/positional %#+v %v", p, ok)
	}
	for _, raw := range []string{`{}`, `{"testcases":null}`, `{"testcases":[{"title":"A"}]}`, `{"testcases":[{"title":"A","category":"happy","priority":null}]}`, `{"testcases":[],"unknown":1e999}`} {
		if _, ok := extractGeneratedTestcases(raw); ok {
			t.Fatalf("invalid source generation accepted %s", raw)
		}
	}
	p, ok = extractGeneratedTestcases(`{"unrelated":true} {"testcases":[{"title":"old","title":"last","category":"happy"}]}`)
	if !ok || p.Testcases[0].Title != "last" {
		t.Fatalf("typed candidate/Value duplicate semantics %#+v %v", p, ok)
	}
}
func TestRuntimeGeneratedTestcasesPersistSourceCountDespitePartialInsert(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "T", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Store.Writer.Exec(`CREATE TRIGGER refuse_one_generated_case BEFORE INSERT ON product_testcases WHEN NEW.title='bad' BEGIN SELECT RAISE(ABORT,'owned insertion failure'); END`); e != nil {
		t.Fatal(e)
	}
	raw := `{"testcases":[{"title":"first","category":"happy"},{"title":"bad","category":"validation"},{"title":"last","category":"edge","steps":["Do"],"expected":"Done"}]}`
	r.persistTestGenerationResult(ctx, "ws", story, LensRunResult{Raw: &raw})
	runs, e := o.Repository.ListTestcaseRuns(ctx, story.ID)
	if e != nil || len(runs) != 1 {
		t.Fatal(runs, e)
	}
	cases, e := o.Repository.ListTestcases(ctx, runs[0].ID)
	if e != nil || len(cases) != 2 || cases[0].Title != "first" || cases[1].Title != "last" || cases[1].OrderIdx != 2 || cases[0].Priority != "medium" || !strings.Contains(cases[1].StepsJSON, `"expected":"Done"`) {
		t.Fatalf("partial source cases %#+v %v", cases, e)
	}
	current, e := o.Repository.GetStory(ctx, story.ID)
	if e != nil || current.Stage != "tests_drafted" {
		t.Fatal(current, e)
	}
	rows, e := o.Repository.ListEvents(ctx, story.ID, ptr("tests"))
	if e != nil || len(rows) != 1 || rows[0].Kind != "tests_drafted" || rows[0].Summary != "test cases generated: 3 case(s) drafted" {
		t.Fatalf("source input-count summary %#+v %v", rows, e)
	}
}
func TestRuntimeGeneratedTestcasesEmptySuccessAndDBRunFailure(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "T", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	raw := `{"testcases":[]}`
	r.persistTestGenerationResult(ctx, "ws", story, LensRunResult{Raw: &raw})
	runs, e := o.Repository.ListTestcaseRuns(ctx, story.ID)
	if e != nil || len(runs) != 1 {
		t.Fatal("valid empty generation must create source run", e)
	}
	if _, e = o.Store.Writer.Exec(`CREATE TRIGGER refuse_generated_run BEFORE INSERT ON product_testcase_runs BEGIN SELECT RAISE(ABORT,'owned run failure'); END`); e != nil {
		t.Fatal(e)
	}
	r.persistTestGenerationResult(ctx, "ws", story, LensRunResult{Raw: &raw})
	rows, e := o.Repository.ListEvents(ctx, story.ID, ptr("tests"))
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	found := false
	for _, row := range rows {
		if row.Kind == "tests_error" && strings.HasPrefix(row.Summary, "test generation failed (db): ") {
			found = true
		}
	}
	if !found {
		t.Fatal("source DB error event absent")
	}
}
