//go:build sqlite_fts5

package designhallhttp

import (
	"context"
	"encoding/json"
	"testing"
)

func TestProjectArtifactContentVersionRoundtrip(t *testing.T) {
	f := setup(t)
	if !f.service.Store().EnsureFTS(context.Background()) {
		t.Fatal("source HTTP fixture requires actual FTS5")
	}
	p := js(f, "editor", "POST", "/design/projects", `{"workspace_id":"w1","name":"Rewards+"}`)
	code(t, p, 201)
	pid := object(t, p)["id"].(string)
	r := js(f, "editor", "POST", "/design/artifacts", `{"workspace_id":"w1","project_id":"`+pid+`","format":"html","title":"Landing","content":"<h1>Win</h1>"}`)
	code(t, r, 201)
	o := object(t, r)
	id := o["artifact"].(map[string]any)["id"].(string)
	v1 := o["version"].(map[string]any)["id"].(string)
	path := "/design/artifacts/" + id
	r = js(f, "editor", "GET", path+"/content", "")
	code(t, r, 200)
	if r.Body.String() != "<h1>Win</h1>" || r.Header().Get("X-Design-Version") != v1 || r.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Fatal(r.Body.String(), r.Header())
	}
	r = js(f, "editor", "PUT", path+"/content", `{"content":"<h1>Win more</h1>","base_version":"`+v1+`"}`)
	code(t, r, 200)
	if object(t, r)["version"].(map[string]any)["seq"] != float64(2) {
		t.Fatal(r.Body.String())
	}
	code(t, js(f, "editor", "PUT", path+"/content", `{"content":"<h1>Lost</h1>","base_version":"`+v1+`"}`), 409)
	code(t, js(f, "editor", "PUT", path+"/content", `{"content":"<script>x</script>"}`), 400)
	r = js(f, "editor", "POST", path+"/versions", `{"message":"Hero v2"}`)
	code(t, r, 201)
	if object(t, r)["version"].(map[string]any)["kind"] != "named" {
		t.Fatal(r.Body.String())
	}
	r = js(f, "editor", "GET", path+"/versions", "")
	var versions []any
	if json.Unmarshal(r.Body.Bytes(), &versions) != nil || len(versions) != 3 {
		t.Fatal(r.Body.String())
	}
	r = js(f, "editor", "GET", path+"/versions/v1/content", "")
	code(t, r, 200)
	if r.Body.String() != "<h1>Win</h1>" {
		t.Fatal(r.Body.String())
	}
	r = js(f, "editor", "POST", path+"/approve", `{}`)
	code(t, r, 200)
	if object(t, r)["status"] != "approved" {
		t.Fatal(r.Body.String())
	}
	r = js(f, "editor", "GET", "/design/search?q=win", "")
	code(t, r, 200)
	var hits []map[string]any
	if json.Unmarshal(r.Body.Bytes(), &hits) != nil || len(hits) != 1 || hits[0]["artifact"].(map[string]any)["id"] != id {
		t.Fatal(r.Body.String())
	}
	r = js(f, "editor", "GET", path, "")
	if object(t, r)["head"].(map[string]any)["seq"] != float64(3) {
		t.Fatal(r.Body.String())
	}
	code(t, js(f, "editor", "DELETE", path, ""), 204)
	r = js(f, "editor", "GET", path, "")
	if object(t, r)["artifact"].(map[string]any)["status"] != "archived" {
		t.Fatal(r.Body.String())
	}
	r = js(f, "editor", "GET", "/design/artifacts", "")
	var rows []any
	if json.Unmarshal(r.Body.Bytes(), &rows) != nil || len(rows) != 0 {
		t.Fatal(r.Body.String())
	}
}
