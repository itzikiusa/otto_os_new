package designhallhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"otto/internal/designhall"
	"strings"
	"sync"
	"testing"
)

func TestSourceArtifactCursorPagesAndStoryProjection(t *testing.T) {
	f := setup(t)
	ids := []string{}
	for _, name := range []string{"One", "Two", "Three"} {
		ids = append(ids, fresh(t, f, "html", name))
	}
	_, e := f.s.Writer.Exec(`INSERT INTO design_links(id,src_artifact_id,dst_kind,dst_id,rel,policy,origin,created_by,created_at)VALUES('source-l1',?,'story','S1','implements','follow_latest','explicit',?,'2026-01-01T00:00:00Z')`, ids[0], f.users["editor"])
	if e != nil {
		t.Fatal(e)
	}
	r := js(f, "viewer", "GET", "/design/artifacts?limit=2", "")
	code(t, r, 200)
	first := array(t, r)
	if len(first) != 2 || r.Header().Get("X-Next-Cursor") == "" {
		t.Fatal(r.Body.String(), r.Header())
	}
	r = js(f, "viewer", "GET", "/design/artifacts?limit=2&cursor="+url.QueryEscape(r.Header().Get("X-Next-Cursor")), "")
	code(t, r, 200)
	second := array(t, r)
	if len(second) != 1 || r.Header().Get("X-Next-Cursor") != "" {
		t.Fatal(r.Body.String(), r.Header())
	}
	all := map[string]bool{}
	for _, v := range append(first, second...) {
		all[v["id"].(string)] = true
	}
	if len(all) != 3 {
		t.Fatal(all)
	}
	for _, id := range ids {
		if !all[id] {
			t.Fatal(id, all)
		}
	}
	r = js(f, "viewer", "GET", "/design/artifacts?story_id=S1", "")
	rows := array(t, r)
	if len(rows) != 1 || rows[0]["id"] != ids[0] || rows[0]["story_ids"].([]any)[0] != "S1" {
		t.Fatal(rows)
	}
	code(t, js(f, "viewer", "GET", "/design/artifacts?cursor=bogus", ""), 400)
}
func TestActualProjectPatchMergeArchiveAndHardDelete(t *testing.T) {
	f := setup(t)
	r := js(f, "editor", "POST", "/design/projects", `{"workspace_id":"w1","name":"  Frames ","description":"kept","meta":{"left":1,"erase":2}}`)
	code(t, r, 201)
	id := object(t, r)["id"].(string)
	path := "/design/projects/" + id
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, body := range []string{`{"name":"Renamed"}`, `{"description":"updated","meta":{"right":3,"erase":null}}`} {
		wg.Add(1)
		go func(b string) {
			defer wg.Done()
			<-start
			r := js(f, "editor", "PATCH", path, b)
			if r.Code != 200 {
				t.Error(r.Code, r.Body.String())
			}
		}(body)
	}
	close(start)
	wg.Wait()
	r = js(f, "viewer", "GET", path, "")
	p := object(t, r)
	if p["name"] != "Renamed" || p["description"] != "updated" {
		t.Fatal(p)
	}
	m := p["meta"].(map[string]any)
	if m["left"] != float64(1) || m["right"] != float64(3) || m["erase"] != nil {
		t.Fatal(m)
	}
	code(t, js(f, "editor", "DELETE", path, ""), 204)
	r = js(f, "viewer", "GET", "/design/projects", "")
	if len(array(t, r)) != 0 {
		t.Fatal(r.Body.String())
	}
	r = js(f, "viewer", "GET", "/design/projects?include_archived=true", "")
	if len(array(t, r)) != 1 {
		t.Fatal(r.Body.String())
	}
	code(t, js(f, "editor", "DELETE", path+"?hard=true", ""), 403)
	code(t, js(f, "admin", "DELETE", path+"?hard=true", ""), 204)
	code(t, js(f, "viewer", "GET", path, ""), 404)
}
func TestSourceQueryEncounterOrderAndDiagnostics(t *testing.T) {
	f := setup(t)
	id, _ := created(t, f, "Visible quokka", "<p>payload</p>")
	for _, tt := range []struct{ path, want string }{
		{"/design/artifacts?include_archived=TRUE", "Failed to deserialize query string: include_archived: provided string was not `true` or `false`"},
		{"/design/artifacts?limit=no", "Failed to deserialize query string: limit: invalid digit found in string"},
		{"/design/artifacts?offset=-9223372036854775809", "Failed to deserialize query string: offset: number too small to fit in target type"},
		{"/design/artifacts?limit=x&limit=2", "Failed to deserialize query string: limit: invalid digit found in string"},
		{"/design/artifacts?limit=2&limit=x", "Failed to deserialize query string: duplicate field `limit`"},
	} {
		r := js(f, "viewer", "GET", tt.path, "")
		code(t, r, 400)
		if r.Body.String() != tt.want {
			t.Fatalf("%s: got %q want %q", tt.path, r.Body.String(), tt.want)
		}
	}
	code(t, js(f, "viewer", "GET", "/design/artifacts/"+id+"/links?artifact_ids=x&artifact_ids=y", ""), 200)
	r := js(f, "viewer", "GET", "/design/search?q=quokka", "")
	code(t, r, 200)
	if len(array(t, r)) != 1 {
		t.Fatal(r.Body.String())
	}
	code(t, js(f, "viewer", "GET", "/design/artifacts?title=%FF&title=x", ""), 200)
	code(t, js(f, "viewer", "GET", "/design/artifacts?status=review", ""), 200)
	code(t, js(f, "viewer", "GET", "/design/artifacts?since=invalid", ""), 400)
}
func TestHTTPScene3DAlwaysUsesProductionValidation(t *testing.T) {
	f := setup(t)
	bytes := []byte(`{"type":"otto-scene3d","version":1,"objects":[{"id":"cube","type":"box","position":[0,0,0,0]}]}`)
	encoded, _ := json.Marshal(string(bytes))
	r := js(f, "editor", "POST", "/design/artifacts", `{"workspace_id":"w1","format":"scene3d","title":"bad tuple","content":`+string(encoded)+`}`)
	code(t, r, 400)
	if !strings.Contains(r.Body.String(), "fewer elements in array") {
		t.Fatal(r.Body.String())
	}
	r = js(f, "editor", "POST", "/design/artifacts", `["w1",null,null,"html","Positional",[],null,"<p>real</p>"]`)
	code(t, r, 201)
	id := object(t, r)["artifact"].(map[string]any)["id"].(string)
	code(t, js(f, "editor", "PUT", "/design/artifacts/"+id+"/content", `{"content":"x","content":"y"}`), 400)
	r = js(f, "editor", "PUT", "/design/artifacts/"+id+"/content", `{"content":1}`)
	if !strings.Contains(r.Body.String(), "invalid JSON body: invalid type: integer `1`, expected a string at line 1 column 12") {
		t.Fatal(r.Body.String())
	}
}
func TestLinksDoNotPermitDeletingExtractedOrUnrelatedRows(t *testing.T) {
	f := setup(t)
	a, b := fresh(t, f, "html", "A"), fresh(t, f, "html", "B")
	r := js(f, "editor", "POST", "/design/artifacts/"+a+"/links", fmt.Sprintf(`{"rel":"references","dst_kind":"artifact","dst_id":%q}`, b))
	code(t, r, 201)
	id := object(t, r)["id"].(string)
	code(t, js(f, "editor", "DELETE", "/design/artifacts/"+b+"/links/"+id, ""), 404)
	row, e := f.service.Store().GetLink(context.Background(), id)
	if e != nil || row == nil {
		t.Fatal(row, e)
	}
	ar, _ := f.service.Store().RequireArtifact(context.Background(), a)
	_, e = f.service.CommitBytes(context.Background(), ar, []byte(`<a href="otto://design/`+b+`">B</a>`), designhall.SaveOptions{Kind: "autosave", Author: designhall.UserAuthor(f.users["editor"]), Validate: true, Change: "content"})
	if e != nil {
		t.Fatal(e)
	}
	links, e := f.service.Store().LinksOut(context.Background(), a)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, l := range links {
		if l.Origin == "extracted" {
			found = true
			code(t, js(f, "editor", "DELETE", "/design/artifacts/"+a+"/links/"+l.ID, ""), 409)
		}
	}
	if !found {
		t.Fatal("no actual extracted link")
	}
}
