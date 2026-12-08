package producthttp

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/product"
	"otto/internal/productrepo"
	"path/filepath"
	"strings"
	"testing"
)

func mediaFixture(t *testing.T) (fixture, *events.Bus, string) {
	t.Helper()
	f := privateFixture(t)
	bus, _ := events.NewBus(64)
	t.Cleanup(bus.Close)
	dir := t.TempDir()
	media, e := product.NewMediaService(product.MediaOptions{Store: f.store, Repository: f.repo, Events: bus, DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	o := f.h.o
	o.Media = media
	grants := access.NewGrantsRepo(f.store)
	o.Guard = func(r *http.Request, a auth.Context, _ string) error {
		need := access.Edit
		if r.Method == "GET" || r.Method == "HEAD" {
			need = access.View
		}
		return grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Product, need, "product feature denied")
	}
	f.h, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	return f, bus, dir
}
func TestMediaHTTPActualUploadReadSaveAnnotationsAndDelete(t *testing.T) {
	t.Parallel()
	f, _, dir := mediaFixture(t)
	path := "/api/v1/product/stories/ours/attachments"
	body := `{"filename":"../mock.html","mime":"text/html","data_b64":"` + base64.StdEncoding.EncodeToString([]byte("<p>first</p>")) + `"}`
	if w := f.body(t, "bob", "POST", path, body, "application/json"); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatal("unauthorized file IO")
	}
	w := f.body(t, "alice", "POST", path, body, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var att productrepo.ProductAttachment
	if e := json.Unmarshal(w.Body.Bytes(), &att); e != nil {
		t.Fatal(e)
	}
	item := "/api/v1/product/attachments/" + att.ID
	if w = f.req(t, "bob", "GET", item); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req(t, "view", "GET", item)
	if w.Code != 200 || w.Body.String() != "<p>first</p>" || w.Header().Get("Content-Type") != "text/html" || w.Header().Get("Content-Disposition") != `inline; filename="mock.html"` || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Security-Policy") != product.AttachmentCSP {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	if w = f.req(t, "view", "HEAD", item); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req(t, "view", "GET", path)
	if w.Code != 200 || !strings.Contains(w.Body.String(), att.ID) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "PATCH", item, `{"filename":"../renamed.html","kind":"   "}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	save := `{"data_b64":"` + base64.StdEncoding.EncodeToString([]byte("<p>second</p>")) + `","base_updated_at":"` + att.UpdatedAt.RFC3339() + `"}`
	if w = f.body(t, "alice", "PUT", item+"/content", save, "application/json"); w.Code != 409 {
		t.Fatal("patch changed timestamp; stale save must fail", w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "PUT", item+"/content", `{"data_b64":"`+base64.StdEncoding.EncodeToString([]byte("<p>second</p>"))+`"}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var newer productrepo.ProductAttachment
	if e := json.Unmarshal(w.Body.Bytes(), &newer); e != nil {
		t.Fatal(e)
	}
	if newer.Filename != "renamed.html" || newer.Mime != "text/html" || newer.Kind != att.Kind || newer.StoragePath == att.StoragePath {
		t.Fatal(newer)
	}
	anns := item + "/annotations"
	w = f.body(t, "alice", "POST", anns, `{"x_pct":125.5,"y_pct":-2,"body":"  exact pin  "}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var ann productrepo.MockupAnnotation
	if e := json.Unmarshal(w.Body.Bytes(), &ann); e != nil {
		t.Fatal(e)
	}
	if ann.XPct != 125.5 || ann.YPct != -2 || ann.Body != "  exact pin  " || ann.StoryID != "ours" || ann.WorkspaceID != "ws" {
		t.Fatal(ann)
	}
	flat := "/api/v1/product/annotations/" + ann.ID
	if w = f.body(t, "bob", "PATCH", flat, `{"resolved":true}`, "application/json"); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.body(t, "alice", "PATCH", flat, `{"resolved":true,"body":null}`, "application/json"); w.Code != 200 || !strings.Contains(w.Body.String(), `"resolved":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "view", "GET", anns); w.Code != 200 || !strings.Contains(w.Body.String(), ann.ID) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "alice", "DELETE", flat); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "alice", "DELETE", item); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e := os.Stat(filepath.Join(dir, newer.StoragePath)); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(dir, att.StoragePath)); e != nil {
		t.Fatal("source keeps prior immutable version", e)
	}
	if w = f.req(t, "alice", "GET", item); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestMediaHTTPExtractorBeforeWorkspaceAndContentGuards(t *testing.T) {
	t.Parallel()
	f, _, _ := mediaFixture(t)
	path := "/api/v1/product/stories/ours/attachments"
	for _, c := range []struct {
		who, body string
		want      int
	}{{"bob", `{}`, 422}, {"alice", `{"filename":"x","mime":"bad","data_b64":"!"}`, 400}, {"alice", `{"filename":"x","mime":"text/plain","data_b64":""}`, 400}, {"alice", `{"filename":"x","mime":"image/png","data_b64":"eA=="}`, 400}, {"alice", `{"filename":"x","mime":"text/plain","data_b64":"eA==","data_b64":"eA=="}`, 422}} {
		w := f.body(t, c.who, "POST", path, c.body, "application/json")
		if w.Code != c.want {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	if w := f.body(t, "alice", "POST", path, `{"filename":"x","mime":"text/plain","data_b64":"eA==","ignored":1e400}`, "application/json"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestMediaHTTPSourceBodyAndRawCapsBeforeAnyFileIO(t *testing.T) {
	f, _, dir := mediaFixture(t)
	path := "/api/v1/product/stories/ours/attachments"
	oversized := base64.StdEncoding.EncodeToString(make([]byte, product.AttachmentMaxRawBytes+1))
	body := `{"filename":"large.txt","mime":"text/plain","data_b64":"` + oversized + `"}`
	w := f.body(t, "alice", "POST", path, body, "application/json")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "attachment exceeds 25 MB cap") {
		t.Fatal(w.Code, w.Body.String())
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatal("raw cap must reject before file IO")
	}
	largeIgnored := `{"filename":"small.txt","mime":"text/plain","data_b64":"eA==","ignored":"` + strings.Repeat("x", 3*1024*1024) + `"}`
	if w = f.body(t, "alice", "POST", path, largeIgnored, "application/json"); w.Code != 200 {
		t.Fatal("source upload40MiB override must exceed default2MiB", w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "POST", path, strings.Repeat(" ", mediaBodyLimit+1), "application/json")
	if w.Code != 413 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestMediaHTTPPassiveHeaderAndStoredPathDefense(t *testing.T) {
	t.Parallel()
	f, _, dir := mediaFixture(t)
	path := "/api/v1/product/stories/ours/attachments"
	w := f.body(t, "alice", "POST", path, `{"filename":"quoted\"\r\n.pdf","mime":"application/pdf","data_b64":"JVBERi0="}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var att productrepo.ProductAttachment
	if e := json.Unmarshal(w.Body.Bytes(), &att); e != nil {
		t.Fatal(e)
	}
	item := "/api/v1/product/attachments/" + att.ID
	w = f.req(t, "view", "GET", item)
	if w.Code != 200 || w.Header().Get("Content-Security-Policy") != "" || strings.ContainsAny(w.Header().Get("Content-Disposition"), "\r\n") || strings.Contains(w.Header().Get("Content-Disposition"), `quoted"`) {
		t.Fatal(w.Code, w.Header())
	}
	outside := filepath.Join(t.TempDir(), "private")
	if e := os.WriteFile(outside, []byte("never leak"), 0600); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(dir, product.AttachmentRoot, "link")
	if e := os.Symlink(outside, link); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.Exec(`UPDATE product_attachments SET storage_path='product/attachments/link' WHERE id=?`, att.ID); e != nil {
		t.Fatal(e)
	}
	w = f.req(t, "alice", "GET", item)
	if w.Code != 403 || strings.Contains(w.Body.String(), "never leak") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "alice", "DELETE", item); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if b, e := os.ReadFile(outside); e != nil || string(b) != "never leak" {
		t.Fatal("outside file changed", string(b), e)
	}
}
