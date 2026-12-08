package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/designhall"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDesignBrandResidualMountedSourceRoutes(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	for _, route := range []struct{ method, path string }{{"GET", "/api/v1/design/artifacts/missing/brand/export"}, {"POST", "/api/v1/design/artifacts/missing/brand/impact"}, {"POST", "/api/v1/design/admin/import"}} {
		status(t, call(t, f.app.handler, route.method, route.path, "", "", nil), 401)
	}
	kitDoc := `{"$schema":"otto-brand/1","name":"Acme Brand Kit","color":{"primary":{"$value":"#5B3DF5"},"ink":{"$value":"#14122B"}},"radius":{"card":{"$value":14}}}`
	create := func(format, studio, title, content string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"workspace_id": ws, "format": format, "studio": studio, "title": title, "content": content})
		response := call(t, f.app.handler, "POST", "/api/v1/design/artifacts", string(body), token, nil)
		status(t, response, 201)
		var out struct {
			Artifact struct {
				ID string `json:"id"`
			} `json:"artifact"`
		}
		if e := json.Unmarshal(response.Body.Bytes(), &out); e != nil || out.Artifact.ID == "" {
			t.Fatal(response.Body.String(), e)
		}
		return out.Artifact.ID
	}
	badBody, _ := json.Marshal(map[string]string{"workspace_id": ws, "format": "otto-brand", "title": "Bad", "content": `{"color":{"x":{"$value":"nope"}}}`})
	status(t, call(t, f.app.handler, "POST", "/api/v1/design/artifacts", string(badBody), token, nil), 400)
	blankBody, _ := json.Marshal(map[string]string{"workspace_id": ws, "format": "otto-brand", "title": "Blank"})
	status(t, call(t, f.app.handler, "POST", "/api/v1/design/artifacts", string(blankBody), token, nil), 201)
	kit := create("otto-brand", "brand", "Acme", kitDoc)
	base := "/api/v1/design/artifacts/" + kit + "/brand/"
	css := call(t, f.app.handler, "GET", base+"export", "", token, nil)
	status(t, css, 200)
	if !strings.Contains(css.Body.String(), "--brand-color-primary: #5B3DF5;") {
		t.Fatal(css.Body.String())
	}
	if !strings.HasPrefix(css.Header().Get("Content-Type"), "text/css") || !strings.Contains(css.Header().Get("Content-Disposition"), "acme-brand-kit.tokens.css") || css.Header().Get("X-Design-Seq") != "1" {
		t.Fatal(css.Header())
	}
	tw := call(t, f.app.handler, "GET", base+"export?format=tailwind", "", token, nil)
	status(t, tw, 200)
	if !strings.Contains(tw.Body.String(), "--color-primary: #5B3DF5;") {
		t.Fatal(tw.Body.String())
	}
	dtcg := call(t, f.app.handler, "GET", base+"export?format=dtcg&version=v1", "", token, nil)
	status(t, dtcg, 200)
	var document map[string]any
	if e := json.Unmarshal(dtcg.Body.Bytes(), &document); e != nil {
		t.Fatal(e)
	}
	if document["color"].(map[string]any)["primary"].(map[string]any)["$value"] != "#5B3DF5" {
		t.Fatal(document)
	}
	status(t, call(t, f.app.handler, "GET", base+"export?format=scss", "", token, nil), 400)
	status(t, call(t, f.app.handler, "GET", base+"export?version=approved", "", token, nil), 404)
	impact := call(t, f.app.handler, "POST", base+"impact", `{}`, token, nil)
	status(t, impact, 200)
	var report struct {
		Base          string `json:"base"`
		Changes       []any  `json:"changes"`
		ArtifactCount int    `json:"artifact_count"`
	}
	if e := json.Unmarshal(impact.Body.Bytes(), &report); e != nil || report.Base != "head" || len(report.Changes) != 0 || report.ArtifactCount != 0 {
		t.Fatal(impact.Body.String(), e)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/design/admin/import", "", token, nil), 200)
}

func TestDesignBrandImpactOriginalHTTPAssertionsAndHiddenConsumers(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	kitDoc := func(color string) string {
		return `{"$schema":"otto-brand/1","name":"Acme Brand Kit","color":{"primary":{"$value":"` + color + `"},"ink":{"$value":"#14122B"}},"radius":{"card":{"$value":14}}}`
	}
	create := func(workspace, format, studio, title, content string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"workspace_id": workspace, "format": format, "studio": studio, "title": title, "content": content})
		response := call(t, f.app.handler, "POST", "/api/v1/design/artifacts", string(body), token, nil)
		status(t, response, 201)
		var out struct {
			Artifact struct {
				ID string `json:"id"`
			} `json:"artifact"`
		}
		if e := json.Unmarshal(response.Body.Bytes(), &out); e != nil {
			t.Fatal(e)
		}
		return out.Artifact.ID
	}
	kit := create(ws, "otto-brand", "brand", "Acme", kitDoc("#5B3DF5"))
	uri := "otto://design/" + kit
	site := create(ws, "otto-site", "site", "Landing", `{"schema_version":1,"type":"otto-site","brand":"`+uri+`","pages":[{"id":"home","sections":[{"id":"hero","props":{"bg":"token:color.primary","r":"token:radius.card"}}]}]}`)
	frame := create(ws, "html", "frames", "Card", `<div style="border-radius:var(--brand-radius-card)"></div>`)
	linkBody, _ := json.Marshal(map[string]string{"rel": "uses_tokens", "dst_kind": "artifact", "dst_id": kit})
	status(t, call(t, f.app.handler, "POST", "/api/v1/design/artifacts/"+frame+"/links", string(linkBody), token, nil), 201)
	path := "/api/v1/design/artifacts/" + kit + "/brand/impact"
	decode := func(body string, credential string) map[string]any {
		t.Helper()
		response := call(t, f.app.handler, "POST", path, body, credential, nil)
		status(t, response, 200)
		var out map[string]any
		if e := json.Unmarshal(response.Body.Bytes(), &out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	report := decode(`{}`, token)
	if report["base"] != "head" || report["artifact_count"] != float64(2) || report["studio_count"] != float64(2) || report["affected_count"] != float64(0) || len(report["changes"].([]any)) != 0 {
		t.Fatal(report)
	}
	body := `{"content":` + kitDoc("#0F9D8A") + `}`
	report = decode(body, token)
	firstChange := report["changes"].([]any)[0].(map[string]any)
	if firstChange["token"] != "color.primary" || firstChange["after"] != "#0F9D8A" || report["affected_count"] != float64(1) || report["affected_by_studio"].([]any)[0].(map[string]any)["studio"] != "site" {
		t.Fatal(report)
	}
	first := report["consumers"].([]any)[0].(map[string]any)
	if first["artifact"].(map[string]any)["id"] != site || first["policy"] != "follow_approved" {
		t.Fatal(first)
	}
	encoded, _ := json.Marshal(first["affected"])
	if string(encoded) != `["color.primary"]` {
		t.Fatal(first)
	}
	encoded, _ = json.Marshal(first["tokens"])
	if string(encoded) != `["color.primary","radius.card"]` {
		t.Fatal(first)
	}
	if len(report["contrast"].(map[string]any)["colors"].([]any)) != 2 {
		t.Fatal(report)
	}
	textBody, _ := json.Marshal(map[string]string{"content": kitDoc("#123456")})
	decode(string(textBody), token)
	invalid := call(t, f.app.handler, "POST", path, `{"content":{"color":{"primary":{"$value":"blue"}}}}`, token, nil)
	status(t, invalid, 400)
	if !strings.Contains(invalid.Body.String(), "color.primary.$value") {
		t.Fatal(invalid.Body.String())
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/design/artifacts/"+frame+"/brand/impact", `{}`, token, nil), 400)
	// A consumer in another workspace contributes only its count, never its data.
	user, userToken := seedAccount(t, f, "brand-impact-editor", false)
	if e := workspaces.New(f.store).SetMember(context.Background(), ws, user.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	if e := f.app.grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.Design, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	owner, _ := seedAccount(t, f, "brand-hidden-owner", false)
	hiddenWS, e := workspaces.New(f.store).Create(context.Background(), "Hidden", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	hidden := create(hiddenWS.ID, "html", "frames", "Do not expose", `token:color.primary`)
	status(t, call(t, f.app.handler, "POST", "/api/v1/design/artifacts/"+hidden+"/links", string(linkBody), token, nil), 201)
	report = decode(body, userToken)
	if report["hidden_count"] != float64(1) || report["artifact_count"] != float64(2) {
		t.Fatal(report)
	}
	encoded, _ = json.Marshal(report)
	if strings.Contains(string(encoded), hidden) || strings.Contains(string(encoded), "Do not expose") {
		t.Fatal("hidden consumer leaked", string(encoded))
	}
}

func TestDesignBrandResidualStrictSerdeHEADAndFallback(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	body, _ := json.Marshal(map[string]string{"workspace_id": ws, "format": "otto-brand", "title": "Private"})
	created := call(t, f.app.handler, "POST", "/api/v1/design/artifacts", string(body), token, nil)
	status(t, created, 201)
	var saved struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
	}
	if e := json.Unmarshal(created.Body.Bytes(), &saved); e != nil {
		t.Fatal(e)
	}
	export := "/api/v1/design/artifacts/" + saved.Artifact.ID + "/brand/export"
	impact := "/api/v1/design/artifacts/" + saved.Artifact.ID + "/brand/impact"
	head := call(t, f.app.handler, "HEAD", export, "", token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Cache-Control") != "no-store" || head.Header().Get("X-Content-Type-Options") != "nosniff" || head.Header().Get("X-Design-Version") == "" {
		t.Fatal(head.Header(), head.Body.String())
	}
	for _, path := range []string{export, impact, "/api/v1/design/admin/import"} {
		status(t, call(t, f.app.handler, "PURGE", path, "", "", nil), 401)
		r := call(t, f.app.handler, "PURGE", path, "", token, nil)
		status(t, r, 405)
		if r.Header().Get("Allow") == "" {
			t.Fatal("method fallback omitted Allow")
		}
	}
	for _, input := range []string{`{"content":{},"content":{}}`} {
		status(t, call(t, f.app.handler, "POST", impact, input, token, nil), 422)
	}
	status(t, call(t, f.app.handler, "POST", impact, `{"content":{"name":"\ud800"}}`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", impact, `[{"color":{}},true]`, token, nil), 400)
	for _, input := range []string{`[]`, `[null]`, `{"Content":{"color":"ignored case"},"unused":"\ud800"}`} {
		status(t, call(t, f.app.handler, "POST", impact, input, token, nil), 200)
	}
	status(t, call(t, f.app.handler, "POST", impact, `{`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", impact, `{}`, token, func(r *http.Request) { r.Header.Del("Content-Type") }), 415)
	status(t, call(t, f.app.handler, "GET", export+"?format=css&format=dtcg", "", token, nil), 400)
	user, userToken := seedAccount(t, f, "brand-viewer", false)
	if e := workspaces.New(f.store).SetMember(context.Background(), ws, user.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	if e := f.app.grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.Design, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", export, "", userToken, nil), 200)
	status(t, call(t, f.app.handler, "HEAD", export, "", userToken, nil), 403)
	status(t, call(t, f.app.handler, "POST", impact, `{}`, userToken, nil), 403)
	status(t, call(t, f.app.handler, "POST", "/api/v1/design/admin/import", "", userToken, nil), 403)
}
func TestDesignResidualLegacyImportActualAppNoDataLossAndIdempotence(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	ctx := context.Background()
	svc := f.app.designHall.service
	var creator string
	if e := f.store.Reader.QueryRowContext(ctx, "SELECT id FROM users WHERE username='repo-rules-root'").Scan(&creator); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.ExecContext(ctx, `INSERT INTO product_stories(id,workspace_id,source_kind,account_id,source_key,title,url,created_by,created_at,updated_at) VALUES('brand-import-story',?,'jira','fixture','PRIV-1','Private source','https://example.invalid',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, ws, creator); e != nil {
		t.Fatal(e)
	}
	relative := "product/attachments/brand-import-story/original.html"
	path := filepath.Join(svc.DataDir(), relative)
	original := []byte("<h1>User's original design</h1>")
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, original, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.ExecContext(ctx, `INSERT INTO product_attachments(id,story_id,workspace_id,filename,mime,size_bytes,sha256,storage_path,kind,source,meta_json,created_by,created_at,updated_at) VALUES('brand-import-attachment','brand-import-story',?,'User screen.html','text/html',?,NULL,?,'design','agent','{}',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, ws, len(original), relative, creator); e != nil {
		t.Fatal(e)
	}
	snapshot, e := os.Stat(path)
	if e != nil {
		t.Fatal(e)
	}
	run := func() designhall.ImportReport {
		t.Helper()
		response := call(t, f.app.handler, "POST", "/api/v1/design/admin/import", "garbage body intentionally ignored", token, nil)
		status(t, response, 200)
		var report designhall.ImportReport
		if e := json.Unmarshal(response.Body.Bytes(), &report); e != nil {
			t.Fatal(e)
		}
		return report
	}
	first := run()
	if first.Created != 1 || first.AttachmentsScanned != 1 || len(first.Errors) != 0 {
		t.Fatal(first)
	}
	mirrored, e := svc.Store().FindBySource(ctx, designhall.SourceAttachment, "brand-import-attachment")
	if e != nil || mirrored == nil {
		t.Fatal(mirrored, e)
	}
	_, body, e := svc.HeadContent(ctx, *mirrored)
	if e != nil || !bytes.Equal(body, original) {
		t.Fatal(string(body), e)
	}
	second := run()
	if second.Created != 0 || second.Synced != 0 || second.Unchanged != 1 || len(second.Errors) != 0 {
		t.Fatal(second)
	}
	actual, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(actual, original) {
		t.Fatal("legacy attachment changed", e)
	}
	after, e := os.Stat(path)
	if e != nil || !after.ModTime().Equal(snapshot.ModTime()) || after.Mode() != snapshot.Mode() {
		t.Fatal("legacy attachment metadata changed", e)
	}
	var storage, stamp string
	if e = f.store.Reader.QueryRowContext(ctx, "SELECT storage_path,updated_at FROM product_attachments WHERE id='brand-import-attachment'").Scan(&storage, &stamp); e != nil || storage != relative || stamp != "2026-01-01T00:00:00Z" {
		t.Fatal("legacy source row changed", storage, stamp, e)
	}
	links, e := svc.Store().LinksOut(ctx, mirrored.ID)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, link := range links {
		if link.Rel == "implements" && link.DstID == "brand-import-story" {
			found = true
		}
	}
	if !found {
		t.Fatal("actual import omitted graph story link", links)
	}
}
func TestDesignBrandResidualCloseJoinsOriginalIOAndPreservesBorrowers(t *testing.T) {
	f, token, _ := repoRulesPrivateFixture(t)
	body := &independentHeldBody{started: make(chan struct{}), release: make(chan struct{}), data: strings.NewReader(`{}`)}
	defer body.Close()
	request := httptest.NewRequest("POST", "/api/v1/design/artifacts/missing/brand/impact", nil)
	request.Body = body
	request.Host = "localhost"
	request.RemoteAddr = "127.0.0.1:32123"
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(w, request) }()
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("impact body not admitted by actual host")
	}
	closed := make(chan error, 1)
	go func() { closed <- f.app.designHall.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		body.Close()
		<-closed
		t.Fatal("design owner did not join original request body")
	}
	if !body.closed.Load() {
		t.Fatal("original body callback was not joined")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("close returned before admitted request joined")
	}
	if w.Code == 200 {
		t.Fatal("closed impact reported success")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/design/artifacts/missing/brand/export", "", token, nil), 503)
}
