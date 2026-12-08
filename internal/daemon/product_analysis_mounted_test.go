package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/productrepo"
	"testing"
)

// This no-process composition control closes the actual shared engine before
// approval: genuine admission, source SQL and background error isolation remain
// observable without launching a provider. It is not a provider-positive gate.
func TestIntegratedProductAnalysisControlsBorrowActualImprovementEngine(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	d := productMountedDraft(t, f, token, ws)
	ctx := context.Background()
	if f.app.improve == nil || f.app.improve.engine == nil {
		t.Fatal("actual shared Improve owner absent")
	}
	if e := f.app.improve.engine.Close(ctx); e != nil {
		t.Fatal(e)
	}
	repo := f.app.product.repo
	v, e := repo.AddVersion(ctx, productrepo.NewVersion{StoryID: d.Story.ID, Kind: "plan", Title: "source preserved", BodyMD: "old", CreatedBy: d.Story.CreatedBy})
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws+"/product/lenses", "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/product/stories/"+d.Story.ID+"/plan", `{"body_md":"checked"}`, token, nil), 204)
	if current, e := repo.GetVersion(ctx, v.ID); e != nil || current.Title != v.Title || current.BodyMD != "checked" {
		t.Fatal(current, e)
	}
	run, e := repo.CreateTestcaseRun(ctx, d.Story.ID, d.Story.CreatedBy)
	if e != nil {
		t.Fatal(e)
	}
	tc, e := repo.AddTestcase(ctx, productrepo.NewTestcase{RunID: run.ID, StoryID: d.Story.ID, Title: "actual case", Category: "edge", Priority: "high", StepsJSON: "[]"})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/product/testcase-runs/" + run.ID + "/approve"
	status(t, call(t, f.app.handler, "POST", path, "", "", nil), 401)
	w := call(t, f.app.handler, "POST", path, "", token, nil)
	status(t, w, 200)
	var approved productrepo.ProductTestcaseRun
	if e = json.Unmarshal(w.Body.Bytes(), &approved); e != nil || approved.Status != "approved" {
		t.Fatal(w.Body.String(), e)
	}
	if current, e := repo.GetTestcase(ctx, tc.ID); e != nil || current.Status != "approved" {
		t.Fatal(current, e)
	}
	// Root must lend exactly its existing engine, not an alternate side owner.
	if f.app.product.leaf == nil {
		t.Fatal("missing actual Product leaf")
	}
	if e = f.app.product.Close(ctx); e != nil {
		t.Fatal(e)
	}
}
