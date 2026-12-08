package producthttp

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/product"
	"otto/internal/productrepo"
	"path/filepath"
	"testing"
)

func TestSourceProductChildrenRouteFilesDocUnderEpicOriginal(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	epic := "ours"
	w := f.body(t, "alice", "POST", "/api/v1/product/stories/"+epic+"/children", `{"title":"Tier ladder","folder":"Design"}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var body product.ProductStoryDetail
	if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil {
		t.Fatal(e)
	}
	if body.Story.ParentID == nil || *body.Story.ParentID != epic {
		t.Fatal(body)
	}
	if body.Story.TreeKind != "doc" {
		t.Fatal(body)
	}
	if body.Story.Folder != "Design" {
		t.Fatal(body)
	}
	if body.Story.WorkspaceID != "ws" {
		t.Fatal(body)
	}
	w = f.body(t, "alice", "POST", "/api/v1/product/stories/"+body.Story.ID+"/children", `{"title":"too deep"}`, "application/json")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "POST", "/api/v1/product/stories/"+epic+"/children", `{"title":"x","tree_kind":"epic"}`, "application/json")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceProductPatchMovesMarksDetachesOneLevelOriginal(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	create := func(title string) string {
		d, e := f.service.CreateDraft(context.Background(), "ws", "alice", &title)
		if e != nil {
			t.Fatal(e)
		}
		return d.Story.ID
	}
	epic, s1, s2 := create("Epic"), create("S1"), create("S2")
	patch := func(id, body string) (int, productrepo.ProductStory) {
		w := f.body(t, "alice", "PATCH", "/api/v1/product/stories/"+id, body, "application/json")
		var row productrepo.ProductStory
		if w.Code == 200 {
			if e := json.Unmarshal(w.Body.Bytes(), &row); e != nil {
				t.Fatal(e)
			}
		}
		return w.Code, row
	}
	code, row := patch(epic, `{"tree_kind":"epic"}`)
	if code != 200 {
		t.Fatal(code)
	}
	if row.TreeKind != "epic" {
		t.Fatal(row)
	}
	code, _ = patch(epic, `{"tree_kind":"saga"}`)
	if code != 400 {
		t.Fatal(code)
	}
	code, row = patch(s1, `{"parent_id":"`+epic+`","folder":"PO"}`)
	if code != 200 {
		t.Fatal(code)
	}
	if row.ParentID == nil || *row.ParentID != epic {
		t.Fatal(row)
	}
	if row.Folder != "PO" {
		t.Fatal(row)
	}
	code, _ = patch(s2, `{"parent_id":"`+s1+`"}`)
	if code != 400 {
		t.Fatal(code)
	}
	code, _ = patch(epic, `{"parent_id":"`+s2+`"}`)
	if code != 400 {
		t.Fatal(code)
	}
	code, _ = patch(s2, `{"parent_id":"`+s2+`"}`)
	if code != 400 {
		t.Fatal(code)
	}
	_, row = patch(s1, `{"folder":"Design"}`)
	if row.ParentID == nil || *row.ParentID != epic {
		t.Fatal(row)
	}
	code, row = patch(s1, `{"parent_id":null}`)
	if code != 200 {
		t.Fatal(code)
	}
	if row.ParentID != nil {
		t.Fatal(row)
	}
}

func TestSourceProductStorySettingsCapturedCWDAndNullBoundaries(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	root := t.TempDir()
	home := filepath.Join(root, "home")
	temp := filepath.Join(root, "temp")
	cwd := filepath.Join(temp, "owned")
	if e := os.MkdirAll(home, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.MkdirAll(cwd, 0700); e != nil {
		t.Fatal(e)
	}
	options := f.h.o
	options.Home = home
	options.TempDir = temp
	h, e := New(options)
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	path := "/api/v1/product/stories/ours"
	data, _ := json.Marshal(map[string]string{"cwd": cwd, "folder": "  PO  "})
	w := f.body(t, "alice", "PATCH", path, string(data), "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	actual, e := f.repo.GetStory(context.Background(), "ours")
	if e != nil || actual.CWD == nil || actual.Folder != "PO" {
		t.Fatal(actual, e)
	}
	expected, e := filepath.EvalSymlinks(cwd)
	if e != nil || *actual.CWD != expected {
		t.Fatal(actual, e)
	}
	w = f.body(t, "alice", "PATCH", path, `{"cwd":null,"stage":"custom-stage","watch_enabled":true,"watch_cadence_min":-7}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	actual, e = f.repo.GetStory(context.Background(), "ours")
	if e != nil || actual.CWD == nil || *actual.CWD != expected || actual.Stage != "custom-stage" || !actual.WatchEnabled || actual.WatchCadenceMin != -7 {
		t.Fatal(actual, e)
	}
	w = f.body(t, "alice", "PATCH", path, `{"cwd":"  "}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	actual, e = f.repo.GetStory(context.Background(), "ours")
	if e != nil || actual.CWD == nil || *actual.CWD != "  " {
		t.Fatal(actual, e)
	}
	events, e := f.repo.ListEvents(context.Background(), "ours", nil)
	if e != nil || len(events) != 3 {
		t.Fatal(events, e)
	}
	for _, event := range events {
		if event.Section != "story" || event.Kind != "patch" || event.Summary != "Story settings updated" || event.ActorID == nil || *event.ActorID != "alice" {
			t.Fatal(event)
		}
	}
	for _, c := range []struct {
		body string
		want int
	}{{`{"parent_id":2}`, 422}, {`{"watch_enabled":"yes"}`, 422}, {`{"tree_kind":"saga"}`, 403}} {
		w = f.body(t, "bob", "PATCH", path, c.body, "application/json")
		if w.Code != c.want {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
}
