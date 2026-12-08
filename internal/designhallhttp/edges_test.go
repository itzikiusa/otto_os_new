package designhallhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/designhall"
	"strings"
	"testing"
)

func array(t *testing.T, r *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	var v []map[string]any
	if e := json.Unmarshal(r.Body.Bytes(), &v); e != nil {
		t.Fatal(e, r.Body.String())
	}
	return v
}
func fresh(t *testing.T, f *fixture, format, title string) string {
	t.Helper()
	r := js(f, "editor", "POST", "/design/artifacts", fmt.Sprintf(`{"workspace_id":"w1","format":%q,"title":%q}`, format, title))
	code(t, r, 201)
	return object(t, r)["artifact"].(map[string]any)["id"].(string)
}
func tagged(f *fixture, path, etag string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "http://owned/api/v1"+path, nil)
	r.Header.Set("Authorization", "Bearer "+f.tokens["editor"])
	r.Header.Set("If-None-Match", etag)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func TestSourceWorkspaceRBACLinksAndSignals(t *testing.T) {
	f := setup(t)
	a, b := fresh(t, f, "scene3d", "Card"), fresh(t, f, "scene3d", "Scene")
	path := "/design/artifacts/"
	r := js(f, "editor", "POST", path+b+"/links", fmt.Sprintf(`{"rel":"embeds","dst_kind":"artifact","dst_id":%q}`, a))
	code(t, r, 201)
	lid := object(t, r)["id"].(string)
	code(t, js(f, "editor", "POST", path+a+"/links", fmt.Sprintf(`{"rel":"embeds","dst_kind":"artifact","dst_id":%q}`, b)), 409)
	r = js(f, "viewer", "GET", path+a+"/links?dir=in", "")
	code(t, r, 200)
	v := object(t, r)
	if len(v["links"].([]any)) != 1 || v["artifacts"].([]any)[0].(map[string]any)["id"] != b {
		t.Fatal(v)
	}
	code(t, js(f, "editor", "DELETE", path+b+"/links/"+lid, ""), 204)
	r = js(f, "editor", "POST", "/design/signals", fmt.Sprintf(`{"artifact_id":%q,"kind":"variant_rejected","payload":{"reason":"too busy"}}`, a))
	code(t, r, 201)
	r = js(f, "viewer", "GET", "/design/signals?artifact_id="+a, "")
	if array(t, r)[0]["payload"].(map[string]any)["reason"] != "too busy" {
		t.Fatal(r.Body.String())
	}
	code(t, js(f, "root", "POST", "/design/admin/prune", `{"artifact_id":"`+a+`"}`), 200)
}
func TestSourceSignalsRequireTheirPayloadKeys(t *testing.T) {
	f := setup(t)
	id, v := created(t, f, "A", "<p>a</p>")
	for kind, key := range map[string]string{"restored": "from_version_id", "reference_added": "target_artifact_id", "forked": "source_artifact_id"} {
		code(t, js(f, "editor", "POST", "/design/signals", fmt.Sprintf(`{"artifact_id":%q,"kind":%q}`, id, kind)), 400)
		r := js(f, "editor", "POST", "/design/signals", fmt.Sprintf(`{"artifact_id":%q,"kind":%q,"version_id":%q,"payload":{%q:"x1"}}`, id, kind, v, key))
		code(t, r, 201)
		if object(t, r)["kind"] != kind {
			t.Fatal(r.Body.String())
		}
	}
}
func TestSourceBulkLinksSkipInvisibleAndMissing(t *testing.T) {
	f := setup(t)
	a, b, c := fresh(t, f, "scene3d", "A"), fresh(t, f, "scene3d", "B"), fresh(t, f, "scene3d", "C")
	for i, pair := range [][2]string{{b, a}, {c, a}} {
		rel := "embeds"
		if i == 1 {
			rel = "references"
		}
		code(t, js(f, "editor", "POST", "/design/artifacts/"+pair[0]+"/links", fmt.Sprintf(`{"rel":%q,"dst_kind":"artifact","dst_id":%q}`, rel, pair[1])), 201)
	}
	hidden := js(f, "root", "POST", "/design/artifacts", `{"workspace_id":"w-denied","format":"html","title":"Hidden"}`)
	code(t, hidden, 201)
	hiddenID := object(t, hidden)["artifact"].(map[string]any)["id"].(string)
	r := js(f, "viewer", "GET", "/design/links?artifact_ids="+a+","+b+",missing,"+hiddenID+","+a, "")
	code(t, r, 200)
	v := object(t, r)
	if len(v["links"].([]any)) != 2 || len(v["artifacts"].([]any)) != 1 || v["artifacts"].([]any)[0].(map[string]any)["id"] != c {
		t.Fatal(v)
	}
	r = js(f, "viewer", "GET", "/design/links?artifact_ids="+a+","+b+"&dir=out", "")
	code(t, r, 200)
	out := object(t, r)["links"].([]any)
	if len(out) != 1 || out[0].(map[string]any)["src_artifact_id"] != b {
		t.Fatal(r.Body.String())
	}
	code(t, js(f, "viewer", "GET", "/design/links?artifact_ids="+a+"&dir=sideways", ""), 400)
	code(t, js(f, "viewer", "GET", "/design/links?artifact_ids=", ""), 400)
	code(t, js(f, "viewer", "GET", "/design/links?artifact_ids="+strings.Repeat("x,", 101), ""), 200)
	ids := []string{}
	for i := 0; i < 101; i++ {
		ids = append(ids, fmt.Sprint(i))
	}
	code(t, js(f, "viewer", "GET", "/design/links?artifact_ids="+strings.Join(ids, ","), ""), 400)
}
func TestSourceRenderedThumbnailsAndSHAKeyedCacheGC(t *testing.T) {
	f := setup(t)
	id := fresh(t, f, "html", "T")
	ar, e := f.service.Store().RequireArtifact(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	wire, _ := json.Marshal(ar.UpdatedAt)
	var stamp string
	_ = json.Unmarshal(wire, &stamp)
	path := "/design/artifacts/" + id + "/thumbnail"
	png := "\x89PNG\r\n\x1a\nrest-of-a-png"
	r := request(f, "editor", "PUT", path, png, "application/octet-stream")
	code(t, r, 200)
	v := object(t, r)
	sha := v["thumb_blob"].(string)
	if sha != designhall.SHA256Hex([]byte(png)) {
		t.Fatal("thumbnail hash", sha)
	}
	if v["updated_at"] != stamp {
		t.Fatal("thumbnail changed edit timestamp")
	}
	r = js(f, "viewer", "GET", path, "")
	code(t, r, 200)
	if r.Body.String() != png || r.Header().Get("Content-Type") != "image/png" {
		t.Fatal(r.Body.String(), r.Header())
	}
	r = js(f, "viewer", "GET", path+"?v="+sha, "")
	if r.Header().Get("Cache-Control") != immutable {
		t.Fatal(r.Header())
	}
	code(t, tagged(f, path, `W/W/"`+sha+`"`), 304)
	webp := "RIFF\x10\x00\x00\x00WEBPVP8 payload"
	code(t, request(f, "editor", "PUT", path, webp, "application/octet-stream"), 200)
	if f.service.Blobs().Exists(context.Background(), sha) {
		t.Fatal("replaced thumbnail not GCd")
	}
	code(t, request(f, "editor", "PUT", path, "<svg/>", "application/octet-stream"), 415)
	code(t, request(f, "editor", "PUT", path, "", "application/octet-stream"), 400)
	code(t, request(f, "editor", "PUT", path, png+strings.Repeat("x", 2*1024*1024), "application/octet-stream"), 413)
	r = js(f, "viewer", "GET", path, "")
	if r.Body.String() != webp || r.Header().Get("Content-Type") != "image/webp" {
		t.Fatal(r.Body.String(), r.Header())
	}
}
func TestSourceConditionalContentAndRestore(t *testing.T) {
	f := setup(t)
	id, v1 := created(t, f, "T", "<p>1</p>")
	path := "/design/artifacts/" + id
	first := js(f, "editor", "GET", path+"/content", "")
	code(t, first, 200)
	etag := first.Header().Get("ETag")
	if first.Header().Get("Cache-Control") != revalidate {
		t.Fatal(first.Header())
	}
	r := tagged(f, path+"/content", etag)
	code(t, r, 304)
	if r.Body.Len() != 0 {
		t.Fatal(r.Body.String())
	}
	code(t, tagged(f, path+"/content", `"deadbeef"`), 200)
	r = js(f, "editor", "GET", path+"/versions/1/content", "")
	if r.Header().Get("Cache-Control") != immutable {
		t.Fatal(r.Header())
	}
	code(t, tagged(f, path+"/versions/1/content", "W/"+etag), 304)
	r = js(f, "editor", "PUT", path+"/content", `{"content":"<p>2</p>"}`)
	code(t, r, 200)
	head := object(t, r)["version"].(map[string]any)["id"].(string)
	countBefore, _ := f.service.Blobs().Usage(context.Background())
	code(t, js(f, "editor", "POST", path+"/versions/"+v1+"/restore", `{"base_version":"stale"}`), 409)
	r = js(f, "editor", "POST", path+"/versions/"+v1+"/restore", `{"base_version":"`+head+`"}`)
	code(t, r, 200)
	if object(t, r)["version"].(map[string]any)["seq"] != float64(3) {
		t.Fatal(r.Body.String())
	}
	restored := object(t, r)["version"].(map[string]any)
	if restored["kind"] != "restore" || restored["provenance"].(map[string]any)["restored_from"] != v1 {
		t.Fatal(restored)
	}
	if count, _ := f.service.Blobs().Usage(context.Background()); count != countBefore {
		t.Fatal("restore copied existing blob", count, countBefore)
	}
	r = js(f, "editor", "GET", path+"/content", "")
	if r.Body.String() != "<p>1</p>" {
		t.Fatal(r.Body.String())
	}
	ar, _ := f.service.Store().RequireArtifact(context.Background(), id)
	version, _ := f.service.HeadVersion(context.Background(), ar)
	blob := f.service.Blobs().Root() + "/" + version.BlobSHA256
	if e := os.Remove(blob); e != nil {
		t.Fatal(e)
	}
	code(t, tagged(f, path+"/content", etag), 304)
	code(t, js(f, "editor", "GET", path+"/content", ""), 404)
}
func TestSourceAutoTidyToggleRootOnly(t *testing.T) {
	f := setup(t)
	code(t, js(f, "editor", "PUT", "/design/admin/auto-tidy", `{"enabled":true}`), 403)
	code(t, js(f, "editor", "GET", "/design/admin/storage", ""), 403)
	if initial, e := f.service.AutoTidySetting(context.Background()); e != nil || initial {
		t.Fatal("failed mutation changed default", initial, e)
	}
	code(t, js(f, "root", "PUT", "/design/admin/auto-tidy", `{"enabled":true}`), 200)
	on, e := f.service.AutoTidySetting(context.Background())
	if e != nil || !on {
		t.Fatal(on, e)
	}
	code(t, js(f, "root", "PUT", "/design/admin/auto-tidy", `{"enabled":false}`), 200)
	on, e = f.service.AutoTidySetting(context.Background())
	if e != nil || on {
		t.Fatal(on, e)
	}
}
func TestSourceExtractorOrderAndConcreteSceneValidator(t *testing.T) {
	f := setup(t)
	if e := access.NewGrantsRepo(f.s).SetGrants(context.Background(), f.users["outsider"], []access.Grant{{Feature: access.Design, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	id, _ := created(t, f, "T", "<p>x</p>")
	path := "/design/artifacts/" + id
	code(t, request(f, "editor", "POST", "/design/artifacts", `{}`, "text/plain"), 415)
	code(t, js(f, "editor", "POST", "/design/artifacts", `{"workspace_id":"w1","format":"scene3d","title":"bad","content":"{}"}`), 400)
	code(t, js(f, "editor", "POST", "/design/artifacts", `{"workspace_id":"w1","format":"scene3d","title":"default"}`), 201)
	code(t, js(f, "editor", "PATCH", path, `{"title":1}`), 422)
	code(t, js(f, "outsider", "PATCH", path, `{"title":1}`), 422)
	code(t, js(f, "outsider", "PUT", path+"/content", `{"content":1}`), 403)
	code(t, js(f, "editor", "PUT", path+"/content", `{"content":1}`), 400)
	code(t, request(f, "editor", "PUT", path+"/content", `{"content":"ok"}`, "Application/JSON"), 200)
	code(t, request(f, "editor", "PUT", path+"/content", `{"content":"ok"}`, "Application/Extra+JSON"), 415)
	code(t, js(f, "editor", "GET", "/design/artifacts?status=review", ""), 200)
	code(t, js(f, "editor", "GET", "/design/artifacts?status=in_review", ""), 400)
	code(t, js(f, "viewer", "GET", "/design/artifacts/missing/links?dir=bad", ""), 404)
	code(t, js(f, "outsider", "GET", path+"/links?dir=bad", ""), 403)
	r := js(f, "editor", "GET", path+"?content=true;bad", "")
	code(t, r, 400)
	code(t, js(f, "editor", "GET", "/design/artifacts?q=a;b", ""), 200)
	code(t, js(f, "editor", "GET", "/design/artifacts?limit=+1", ""), 400)
	code(t, js(f, "editor", "GET", "/design/artifacts?limit=%2B1", ""), 200)
}
func TestRequiredCompositionRejectsTypedNilAndDifferentState(t *testing.T) {
	f := setup(t)
	o := f.h.o
	var nilValidator *strictFixtureValidator
	o.Validator = nilValidator
	if _, e := New(o); e == nil {
		t.Fatal("typed nil validator")
	}
	o = f.h.o
	o.Policy = nil
	if _, e := New(o); e == nil {
		t.Fatal("missing policy")
	}
	o = f.h.o
	o.Resolve = nil
	if _, e := New(o); e == nil {
		t.Fatal("missing authentication")
	}
}
