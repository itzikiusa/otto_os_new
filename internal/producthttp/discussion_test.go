package producthttp

import (
	"context"
	"encoding/json"
	"otto/internal/productrepo"
	"testing"
)

func TestSourceProductQuestionCRUDUsesOwningWorkspaceAndRetainsNullAnswer(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	path := "/api/v1/product/stories/ours/questions"
	w := f.body(t, "alice", "POST", path, `{"text":"  Exact question  ","ignored":1e400}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var q productrepo.ProductQuestion
	if e := json.Unmarshal(w.Body.Bytes(), &q); e != nil {
		t.Fatal(e)
	}
	if q.Text != "  Exact question  " || q.Rationale != "" || q.Category != "general" || q.CreatedBy != "alice" || q.AnalysisID != nil {
		t.Fatal(q)
	}
	flat := "/api/v1/product/questions/" + q.ID
	w = f.body(t, "bob", "PATCH", flat, `{"answer":"foreign"}`, "application/json")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "PATCH", flat, `{"answer":"kept","status":"answered"}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "PATCH", flat, `{"answer":null,"text":"Updated"}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	got, e := f.repo.GetQuestion(context.Background(), q.ID)
	if e != nil || got.Answer == nil || *got.Answer != "kept" || got.Text != "Updated" || got.Status != "answered" {
		t.Fatal(got, e)
	}
	events, e := f.repo.ListEvents(context.Background(), "ours", nil)
	if e != nil || len(events) != 1 || events[0].Section != "questions" || events[0].Kind != "create" || events[0].Summary != "Question added:   Exact question  " || events[0].ActorID == nil || *events[0].ActorID != "alice" {
		t.Fatal(events, e)
	}
	if w = f.req(t, "view", "DELETE", flat); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "alice", "DELETE", flat); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e = f.repo.GetQuestion(context.Background(), q.ID); e == nil {
		t.Fatal("question survived delete")
	}
}
func TestSourceProductNoteCRUDAndExtractorOrdering(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	for _, c := range []struct {
		who, body string
		want      int
	}{{"bob", `{}`, 422}, {"bob", `{"body":"foreign"}`, 403}, {"view", `{"body":"view"}`, 403}} {
		w := f.body(t, c.who, "POST", "/api/v1/product/stories/ours/notes", c.body, "application/json")
		if w.Code != c.want {
			t.Fatalf("%+v: %d %s", c, w.Code, w.Body.String())
		}
	}
	w := f.body(t, "alice", "POST", "/api/v1/product/stories/ours/notes", `["Exact note",""]`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var n productrepo.ProductNote
	if e := json.Unmarshal(w.Body.Bytes(), &n); e != nil {
		t.Fatal(e)
	}
	if n.Body != "Exact note" || n.Section == nil || *n.Section != "" || n.AuthorID != "alice" {
		t.Fatal(n)
	}
	events, e := f.repo.ListEvents(context.Background(), "ours", nil)
	if e != nil || len(events) != 1 || events[0].Section != "" || events[0].Summary != "Note added" {
		t.Fatal(events, e)
	}
	flat := "/api/v1/product/notes/" + n.ID
	w = f.body(t, "alice", "PATCH", flat, `{"body":"Edited"}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	got, e := f.repo.GetNote(context.Background(), n.ID)
	if e != nil || got.Body != "Edited" || got.Section == nil || *got.Section != "" {
		t.Fatal(got, e)
	}
	if w = f.req(t, "bob", "DELETE", flat); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "alice", "DELETE", flat); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e = f.repo.GetNote(context.Background(), n.ID); e == nil {
		t.Fatal("note survived delete")
	}
}
