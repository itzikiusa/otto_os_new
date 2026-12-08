package producthttp

import (
	"context"
	"encoding/json"
	"otto/internal/productrepo"
	"testing"
)

func TestSourceProductLearningsGlobalReadAndOwningWorkspaceWrites(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	w := f.body(t, "bob", "POST", "/api/v1/workspaces/other/product/learnings", `{"kind":"lesson","title":"Global","body":"Exact","refs":{"z":1.0,"a":2},"source_story_id":"theirs"}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var l productrepo.ProductLearning
	if e := json.Unmarshal(w.Body.Bytes(), &l); e != nil {
		t.Fatal(e)
	}
	if l.WorkspaceID != "other" || l.CreatedBy != "bob" || !l.Active || l.Tags != "" || l.RefsJSON != `{"z":1.0,"a":2}` || l.SourceStoryID == nil || *l.SourceStoryID != "theirs" {
		t.Fatal(l)
	}
	w = f.req(t, "alice", "GET", "/api/v1/workspaces/ws/product/learnings")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var all []productrepo.ProductLearning
	if e := json.Unmarshal(w.Body.Bytes(), &all); e != nil || len(all) != 1 || all[0].ID != l.ID {
		t.Fatal(all, e)
	}
	flat := "/api/v1/product/learnings/" + l.ID
	if w = f.body(t, "alice", "PATCH", flat, `{"title":"denied"}`, "application/json"); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.body(t, "bob", "PATCH", flat, `{"active":false,"refs":null}`, "application/json"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	got, e := f.repo.GetLearning(context.Background(), l.ID)
	if e != nil || got.Active || got.RefsJSON != l.RefsJSON {
		t.Fatal(got, e)
	}
	w = f.req(t, "alice", "GET", "/api/v1/workspaces/ws/product/learnings?active=true")
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "bob", "POST", flat+"/accept"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	got, e = f.repo.GetLearning(context.Background(), l.ID)
	if e != nil || !got.Active {
		t.Fatal(got, e)
	}
	if w = f.req(t, "alice", "DELETE", flat); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "bob", "DELETE", flat); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e = f.repo.GetLearning(context.Background(), l.ID); e == nil {
		t.Fatal("learning survived delete")
	}
}
func TestSourceProductLearningsTypedExtractorsBeforeWorkspace(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/api/v1/workspaces/other/product/learnings?active=yes", "", 400},
		{"GET", "/api/v1/workspaces/other/product/learnings?active=true&active=false", "", 400},
		{"GET", "/api/v1/workspaces/other/product/learnings?active=true", "", 403},
		{"POST", "/api/v1/workspaces/other/product/learnings", `{"kind":"x"}`, 422},
		{"POST", "/api/v1/workspaces/other/product/learnings", `{"kind":"x","title":"t","body":"b"}`, 403},
		{"POST", "/api/v1/workspaces/ws/product/learnings", `{"kind":"x","title":"t","body":"b","refs":1e400}`, 400},
	} {
		w := f.body(t, "alice", c.method, c.path, c.body, "application/json")
		if w.Code != c.want {
			t.Fatalf("%+v: %d %s", c, w.Code, w.Body.String())
		}
	}
	w := f.body(t, "alice", "POST", "/api/v1/workspaces/ws/product/learnings", `["pattern","Title","Body"]`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var l productrepo.ProductLearning
	if e := json.Unmarshal(w.Body.Bytes(), &l); e != nil || l.RefsJSON != "[]" || l.Tags != "" {
		t.Fatal(l, e)
	}
}

func TestSourceProductCreateAndListLearningOriginal(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	w := f.body(t, "alice", "POST", "/api/v1/workspaces/ws/product/learnings", `{"kind":"pattern","title":"Use strong types","body":"Always wrap primitives in newtype structs"}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var created productrepo.ProductLearning
	if e := json.Unmarshal(w.Body.Bytes(), &created); e != nil {
		t.Fatal(e)
	}
	if created.Kind != "pattern" {
		t.Fatal(created)
	}
	if created.Title != "Use strong types" {
		t.Fatal(created)
	}
	w = f.req(t, "alice", "GET", "/api/v1/workspaces/ws/product/learnings")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var list []productrepo.ProductLearning
	if e := json.Unmarshal(w.Body.Bytes(), &list); e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 {
		t.Fatal(list)
	}
}
func TestSourceProductFlatPatchLearningOriginal(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	w := f.body(t, "alice", "POST", "/api/v1/workspaces/ws/product/learnings", `{"kind":"anti-pattern","title":"Global mutable state","body":"Avoid shared mutable state"}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var created productrepo.ProductLearning
	if e := json.Unmarshal(w.Body.Bytes(), &created); e != nil {
		t.Fatal(e)
	}
	if created.ID == "" {
		t.Fatal("id field")
	}
	w = f.body(t, "alice", "PATCH", "/api/v1/product/learnings/"+created.ID, `{"title":"Avoid global mutable state"}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var updated productrepo.ProductLearning
	if e := json.Unmarshal(w.Body.Bytes(), &updated); e != nil {
		t.Fatal(e)
	}
	if updated.Title != "Avoid global mutable state" {
		t.Fatal(updated)
	}
	if updated.Kind != "anti-pattern" {
		t.Fatal(updated)
	}
}
