package producthttp

import (
	"context"
	"encoding/json"
	"otto/internal/productrepo"
	"testing"
)

func TestSourceProductTranscriptWriteAndDeleteActualOwnership(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	path := "/api/v1/product/stories/ours/transcripts"
	w := f.body(t, "bob", "POST", path, `{"body":"foreign"}`, "application/json")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "POST", path, `{"body":"Exact transcript"}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var tr productrepo.ProductTranscript
	if e := json.Unmarshal(w.Body.Bytes(), &tr); e != nil {
		t.Fatal(e)
	}
	if tr.Body != "Exact transcript" || tr.Title != "" || tr.CreatedBy != "alice" || tr.StoryID != "ours" {
		t.Fatal(tr)
	}
	flat := "/api/v1/product/transcripts/" + tr.ID
	if w = f.req(t, "bob", "DELETE", flat); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "alice", "DELETE", flat); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e := f.repo.GetTranscript(context.Background(), tr.ID); e == nil {
		t.Fatal("transcript survived delete")
	}
}
func TestSourceProductTestcaseMutationsKeepRunAuthorityAndSourcePartialOrder(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	ctx := context.Background()
	run, e := f.repo.CreateTestcaseRun(ctx, "ours", "alice")
	if e != nil {
		t.Fatal(e)
	}
	other, e := f.repo.CreateTestcaseRun(ctx, "theirs", "bob")
	if e != nil {
		t.Fatal(e)
	}
	makeCase := func(r, s, title string, idx int64) productrepo.ProductTestcase {
		c, e := f.repo.AddTestcase(ctx, productrepo.NewTestcase{RunID: r, StoryID: s, Title: title, Category: "happy", Priority: "high", StepsJSON: "[]", OrderIdx: idx})
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	one := makeCase(run.ID, "ours", "one", 10)
	two := makeCase(run.ID, "ours", "two", 20)
	foreign := makeCase(other.ID, "theirs", "foreign", 30)
	flat := "/api/v1/product/testcases/" + one.ID
	w := f.body(t, "bob", "PATCH", flat, `{"title":"foreign"}`, "application/json")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "PATCH", flat, `{"steps":{"z":1.0,"a":2},"review_note":"kept","order_idx":-2}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "PATCH", flat, `{"review_note":null,"steps":null}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	got, e := f.repo.GetTestcase(ctx, one.ID)
	if e != nil || got.ReviewNote == nil || *got.ReviewNote != "kept" || got.OrderIdx != -2 || got.StepsJSON != `{"z":1.0,"a":2}` {
		t.Fatal(got, e)
	}
	base := "/api/v1/product/testcase-runs/" + run.ID + "/testcases/"
	w = f.body(t, "alice", "POST", base+"bulk-approve", `{"ids":["`+one.ID+`","`+one.ID+`","`+foreign.ID+`"]}`, "application/json")
	if w.Code != 200 || w.Body.String() != `{"approved":1}` {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "POST", base+"bulk-approve", `{"ids":["`+one.ID+`"]}`, "application/json")
	if w.Code != 200 || w.Body.String() != `{"approved":0}` {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "POST", base+"reorder", `{"ordered_ids":["`+two.ID+`","`+foreign.ID+`","`+two.ID+`"]}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	got, e = f.repo.GetTestcase(ctx, two.ID)
	if e != nil || got.OrderIdx != 2 {
		t.Fatal(got, e)
	}
	got, e = f.repo.GetTestcase(ctx, one.ID)
	if e != nil || got.OrderIdx != -2 || got.Status != "approved" {
		t.Fatal(got, e)
	}
	got, e = f.repo.GetTestcase(ctx, foreign.ID)
	if e != nil || got.OrderIdx != 30 || got.Status != "draft" {
		t.Fatal(got, e)
	}
}
