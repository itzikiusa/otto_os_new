package producthttp

import (
	"context"
	"encoding/json"
	"otto/internal/canvas"
	"strings"
	"testing"
)

func linkedCanvasFixture(t *testing.T) (fixture, *canvas.Repo) {
	t.Helper()
	f := privateFixture(t)
	repo := canvas.NewRepo(f.store)
	o := f.h.o
	o.Canvas = repo
	h, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	f.h = h
	return f, repo
}
func TestLinkedCanvasesSourceStoryViewerSummaryOrderAndCrossWorkspace(t *testing.T) {
	t.Parallel()
	f, repo := linkedCanvasFixture(t)
	ctx := context.Background()
	story := "ours"
	if w := f.req(t, "view", "GET", "/api/v1/product/stories/ours/linked-canvases"); w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	first, err := repo.Create(ctx, canvas.NewScene{WorkspaceID: "ws", StoryID: &story, Title: "First", DocJSON: `{"schema":1,"nodes":[],"edges":[],"slides":[]}`, Provider: "claude", CreatedBy: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.Create(ctx, canvas.NewScene{WorkspaceID: "other", StoryID: &story, Title: "Cross-workspace source link", DocJSON: `{"schema":1,"nodes":[],"edges":[],"slides":[]}`, Provider: "codex", CreatedBy: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE canvas_scenes SET updated_at=CASE id WHEN ? THEN '2026-10-01T00:00:00Z' ELSE '2026-10-02T00:00:00Z' END WHERE id IN (?,?)`, first.ID, first.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	w := f.req(t, "view", "GET", "/api/v1/product/stories/ours/linked-canvases")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var rows []map[string]json.RawMessage
	if err = json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if string(rows[0]["id"]) != `"`+second.ID+`"` || string(rows[1]["id"]) != `"`+first.ID+`"` || string(rows[0]["workspace_id"]) != `"other"` {
		t.Fatal(rows)
	}
	for _, row := range rows {
		for _, key := range []string{"doc_json", "provider", "created_by", "session_id"} {
			if _, ok := row[key]; ok {
				t.Fatal("not source summary", key)
			}
		}
		if string(row["thumbnail"]) != "null" || string(row["section"]) != "null" {
			t.Fatal(row)
		}
	}
	// Product:View and story Viewer suffice; no Canvas grant or per-scene role fence.
	if len(rows[0]) != 9 {
		t.Fatal("summary wire fields", rows[0])
	}
}
func TestLinkedCanvasesSourceAdmissionMethodsAndPathOrder(t *testing.T) {
	t.Parallel()
	f, _ := linkedCanvasFixture(t)
	for _, tc := range []struct {
		who, method, path string
		want              int
	}{{"", "GET", "ours", 401}, {"bob", "GET", "ours", 403}, {"alice", "GET", "missing", 404}, {"view", "HEAD", "ours", 403}, {"alice", "HEAD", "ours", 200}, {"alice", "POST", "ours", 405}} {
		w := f.req(t, tc.who, tc.method, "/api/v1/product/stories/"+tc.path+"/linked-canvases")
		if w.Code != tc.want {
			t.Fatal(tc, w.Code, w.Body.String())
		}
		if tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal("HEADbody", w.Body.String())
		}
	}
	if w := f.req(t, "alice", "GET", "/api/v1/product/stories/%FF/linked-canvases"); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.req(t, "", "GET", "/api/v1/product/stories/%FF/linked-canvases"); w.Code != 401 {
		t.Fatal("auth must precede path extraction", w.Code)
	}
	if !Handles("/api/v1/product/stories/id/linked-canvases") || Handles("/api/v1/product/stories/id/linked-canvases/") {
		t.Fatal("route shape")
	}
	f2 := privateFixture(t)
	o := f.h.o
	o.Canvas = canvas.NewRepo(f2.store)
	if _, err := New(o); err == nil {
		t.Fatal("foreign Canvas authority")
	}
	o = f.h.o
	o.Canvas = nil
	h, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	f.h = h
	if w := f.req(t, "alice", "GET", "/api/v1/product/stories/ours/linked-canvases"); w.Code != 404 || strings.TrimSpace(w.Body.String()) == "[]" {
		t.Fatal("missing dependency fake success", w.Code, w.Body.String())
	}
}
