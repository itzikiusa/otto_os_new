package site

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/designhallhttp"
	"otto/internal/identity"
	"otto/internal/serdejson"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type siteFixture struct {
	s             *state.Store
	svc           *designhall.Service
	h             *Handler
	users, tokens map[string]string
}

func privateSite(t *testing.T) *siteFixture {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := &siteFixture{s: s, svc: designhall.NewService(designhall.NewStore(s), t.TempDir(), nil), users: map[string]string{}, tokens: map[string]string{}}
	repo := auth.New(s)
	for _, name := range []string{"root", "editor", "viewer", "outsider"} {
		u, e := identity.New(s).Create(ctx, name, "private-fixture-hash", name, name == "root")
		if e != nil {
			t.Fatal(e)
		}
		token, _, e := repo.IssueAPIToken(ctx, u.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		f.users[name], f.tokens[name] = u.ID, token
		cap := access.Edit
		if name == "viewer" || name == "outsider" {
			cap = access.View
		}
		if e = access.NewGrantsRepo(s).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Design, Capability: cap}}); e != nil {
			t.Fatal(e)
		}
	}
	for _, w := range []string{"w1", "w-denied"} {
		_, e = s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES(?,?,?,'2026-01-01T00:00:00Z')`, w, w, t.TempDir())
		if e != nil {
			t.Fatal(e)
		}
	}
	for _, n := range []string{"editor", "viewer"} {
		_, e = s.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w1',?,?)`, f.users[n], n)
		if e != nil {
			t.Fatal(e)
		}
	}
	guard := func(r *http.Request, a auth.Context, _ string) error {
		sid := a.ManagedSessionID
		if sid == nil {
			sid = a.MCPSessionID
		}
		if sid == nil || r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" {
			return nil
		}
		var raw string
		if e := s.Reader.QueryRowContext(r.Context(), `SELECT meta_json FROM sessions WHERE id=?`, *sid).Scan(&raw); e != nil {
			return core.Error{Kind: core.Forbidden, Detail: "read-only"}
		}
		if _, e := serdejson.ParseValue([]byte(raw)); e != nil {
			return core.Error{Kind: core.Forbidden, Detail: "read-only"}
		}
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) != nil || m["read_only"] == true {
			return core.Error{Kind: core.Forbidden, Detail: "read-only"}
		}
		return nil
	}
	f.h, e = New(Options{Service: f.svc, Resolve: func(r *http.Request) (auth.Context, error) {
		return repo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Policy: designhallhttp.NewPolicy(s, guard)})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *siteFixture) call(user, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://owned/api/v1"+path, strings.NewReader(body))
	if user != "" {
		r.Header.Set("Authorization", "Bearer "+f.tokens[user])
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func (f *siteFixture) create(t *testing.T, format, title string, b []byte) designhall.SaveResult {
	t.Helper()
	r, e := f.svc.CreateArtifact(context.Background(), designhall.CreateInput{WorkspaceID: "w1", Format: format, Title: title, Content: b, CreatedBy: f.users["root"], Author: designhall.UserAuthor(f.users["root"]), Meta: json.RawMessage(`{}`), Validate: true})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func siteParts(t *testing.T, f *siteFixture) (designhall.SaveResult, designhall.SaveResult) {
	t.Helper()
	k := f.create(t, "otto-brand", "Acme", []byte(`{"$schema":"otto-brand/1","color":{"primary":{"$value":"#5B3DF5"},"surfaceAlt":{"$value":"#F6F4FF"}}}`))
	card := f.create(t, "scene3d", "Rewards Card 3D", nil)
	raw := `{"type":"otto-site","version":1,"title":"Rewards+ landing page","brand":"otto://design/` + k.Artifact.ID + `","pages":[{"id":"home","sections":[{"id":"nav","block":"nav/bar","props":{"logo":"acme"},"blocks":[{"id":"l1","block":"item/link","props":{"label":"Tiers","href":"page:tiers"}}]},{"id":"hero","block":"hero/split","props":{"headline":"Every purchase moves you up."},"blocks":[{"id":"card","block":"embed/3d","props":{"src":"otto://design/` + card.Artifact.ID + `@approved"}}]}]},{"id":"tiers","slug":"tiers","sections":[{"id":"t","block":"hero/centered","props":{"headline":"Climb faster."}}]}]}`
	return f.create(t, "otto-site", "Rewards+ landing page", []byte(raw)), card
}
func TestSourceZIPExportActualServiceRecordsPinnedPublish(t *testing.T) {
	f := privateSite(t)
	site, card := siteParts(t, f)
	w := f.call("editor", "POST", "/design/artifacts/"+site.Artifact.ID+"/export", `{"target":"zip"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w.Header().Get("Content-Type") != "application/zip" || !strings.Contains(w.Header().Get("Content-Disposition"), "rewards-landing-page-v1.zip") {
		t.Fatal(w.Header())
	}
	files, ok := ReadZIP(w.Body.Bytes())
	if !ok {
		t.Fatal("ZIP")
	}
	names := []string{}
	texts := map[string]string{}
	for _, f := range files {
		names = append(names, f.Name)
		texts[f.Name] = string(f.Bytes)
	}
	if strings.Join(names, ",") != "index.html,tiers.html,site.css,otto-publish.json" {
		t.Fatal(names)
	}
	for _, s := range []string{"Every purchase moves you up.", `href="tiers.html"`, `os-card3d__name">Rewards Card 3D<`} {
		if !strings.Contains(texts["index.html"], s) {
			t.Fatal(s, texts["index.html"])
		}
	}
	if strings.Contains(strings.ToLower(texts["index.html"]), "<script") {
		t.Fatal("script")
	}
	for _, s := range []string{"--brand-color-primary: #5B3DF5;", "--brand-color-surface-alt: #F6F4FF;", "--os-surface-alt: var(--brand-color-surface-alt);"} {
		if !strings.Contains(texts["site.css"], s) {
			t.Fatal(s)
		}
	}
	rows, e := f.svc.Store().ListPublishes(context.Background(), site.Artifact.ID)
	if e != nil || len(rows) != 1 || rows[0].ID != w.Header().Get("X-Design-Publish") || rows[0].Target != "zip" {
		t.Fatal(rows, e)
	}
	var pins []PinnedRef
	if e = json.Unmarshal(rows[0].PinnedSet, &pins); e != nil {
		t.Fatal(e)
	}
	if len(pins) != 3 || pins[0].Role != "site" || pins[0].ArtifactID != site.Artifact.ID || pins[1].Role != "brand" || pins[1].Missing || pins[2].ArtifactID != card.Artifact.ID || *pins[2].VersionID != card.Version.ID || pins[2].Policy != "follow_approved" {
		t.Fatal(pins)
	}
	var manifest, pinned any
	_ = json.Unmarshal([]byte(texts["otto-publish.json"]), &manifest)
	_ = json.Unmarshal(rows[0].PinnedSet, &pinned)
	if !reflectEqual(manifest, pinned) {
		t.Fatal(manifest, pinned)
	}
}
func reflectEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
func TestSourceLocalPublishPreviewAndPolicy(t *testing.T) {
	f := privateSite(t)
	site, _ := siteParts(t, f)
	base := "/design/artifacts/" + site.Artifact.ID
	w := f.call("editor", "POST", base+"/export", `{"target":"local"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var r SiteLocalResponse
	if e := json.Unmarshal(w.Body.Bytes(), &r); e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(r.URL, "/api/v1"+base+"/preview?publish=") || r.Pages[1].File != "tiers.html" {
		t.Fatal(r)
	}
	w = f.call("viewer", "GET", base+"/preview?publish="+r.Publish.ID, "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Security-Policy"), "sandbox") || !strings.Contains(w.Body.String(), "<style>") || !strings.Contains(w.Body.String(), "/preview/tiers?publish="+r.Publish.ID) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("viewer", "GET", base+"/preview/tiers", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Climb faster.") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, c := range []struct {
		user, method, path, body string
		status                   int
	}{{"viewer", "GET", base + "/preview/nope", "", 404}, {"editor", "POST", base + "/export", `{"target":"claude_artifact"}`, 400}, {"viewer", "POST", base + "/export", `{"target":"zip"}`, 403}, {"outsider", "GET", base + "/preview", "", 403}, {"", "GET", base + "/preview", "", 401}, {"viewer", "HEAD", base + "/preview", "", 403}} {
		w = f.call(c.user, c.method, c.path, c.body)
		if w.Code != c.status || c.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
}
func TestSourcePublishedPosterSurvivesThumbnailReplacement(t *testing.T) {
	f := privateSite(t)
	site, card := siteParts(t, f)
	base := "/design/artifacts/" + site.Artifact.ID
	publish := func() string {
		w := f.call("editor", "POST", base+"/export", `{"target":"local"}`)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var r SiteLocalResponse
		_ = json.Unmarshal(w.Body.Bytes(), &r)
		return r.Publish.ID
	}
	absent := publish()
	setThumb := func(data []byte) {
		if _, e := f.svc.SetThumbnail(context.Background(), card.Artifact, data); e != nil {
			t.Fatal(e)
		}
	}

	one, two := []byte("\x89PNG\r\n\x1a\npublished"), []byte("\x89PNG\r\n\x1a\nnew-thumb")
	setThumb(one)
	captured := publish()
	setThumb(two)
	w := f.call("viewer", "GET", base+"/preview?publish="+captured, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), base64.StdEncoding.EncodeToString(one)) || strings.Contains(w.Body.String(), base64.StdEncoding.EncodeToString(two)) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("viewer", "GET", base+"/preview?publish="+absent, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), base64.StdEncoding.EncodeToString(one)) || strings.Contains(w.Body.String(), base64.StdEncoding.EncodeToString(two)) {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceAssetSniffQueryAndBudgetBeforeRead(t *testing.T) {
	for _, c := range []struct {
		b   []byte
		ext string
	}{{[]byte{0x89, 0x50, 0x4e, 0x47, 0x0d}, "png"}, {[]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), "webp"}, {[]byte("<svg"), ""}} {
		ext, _ := sniffImage(c.b)
		if ext != c.ext {
			t.Fatal(c, ext)
		}
	}
	if querySafe(`v12"><script>`) != "v12script" {
		t.Fatal("query")
	}
	b := newExportBudget(12)
	if e := b.reserve("first", 8); e != nil {
		t.Fatal(e)
	}
	_ = b.reserve("first", 8)
	if b.reserve("next", 5) == nil || b.used != 8 {
		t.Fatal(b)
	}
	if e := b.reserve("last", 4); e != nil || b.used != 12 {
		t.Fatal(b, e)
	}
	f := privateSite(t)
	ctx := context.Background()
	sha, e := f.svc.Blobs().Put(ctx, []byte("12345678"))
	if e != nil {
		t.Fatal(e)
	}
	next, e := f.svc.Blobs().Put(ctx, []byte("12345"))
	if e != nil {
		t.Fatal(e)
	}
	b = newExportBudget(12)
	r, e := readAsset(ctx, f.svc, sha, "first", assetMode{kind: modeFiles}, b)
	if e != nil || string(r) != "12345678" {
		t.Fatal(string(r), e)
	}
	if _, e = readAsset(ctx, f.svc, next, "next", assetMode{kind: modeFiles}, b); e == nil || b.used != 8 {
		t.Fatal(b, e)
	}
}

func TestSourceExportRevalidatesTypedDefaults(t *testing.T) {
	f := privateSite(t)
	site := f.create(t, "otto-site", "Legacy omitted version", []byte(`{"type":"otto-site","pages":[{"id":"home"}]}`))
	w := f.call("editor", "POST", "/design/artifacts/"+site.Artifact.ID+"/export", `{"target":"zip"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid site: Invalid(") {
		t.Fatal(w.Code, "typed default revalidation failed")
	}
}
func TestSourceBrandJSONNullIsReadableNotMissing(t *testing.T) {
	f := privateSite(t)
	site, _ := siteParts(t, f)
	doc, e := ParseSiteDoc(mustVersionBytes(t, f, site.Version))
	if e != nil {
		t.Fatal(e)
	}
	u := designhall.ParseDesignURI(*doc.Brand)
	brand, e := f.svc.Store().RequireArtifact(context.Background(), u.ArtifactID)
	if e != nil {
		t.Fatal(e)
	}
	sha, e := f.svc.Blobs().Put(context.Background(), []byte("null"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.s.Writer.Exec(`UPDATE design_versions SET blob_sha256=? WHERE id=?`, sha, *brand.HeadVersionID); e != nil {
		t.Fatal(e)
	}
	warnings := []string{}
	r, e := resolve(context.Background(), f.svc, f.h.o.Policy, mustIdentity(t, f, "root"), site.Artifact, site.Version, doc, nil, assetMode{kind: modeFiles})
	if e != nil {
		t.Fatal(e)
	}
	warnings = append(warnings, r.Warnings...)
	p := PinnedRole(r.Pinned, "brand")
	if p == nil || p.Missing || len(warnings) != 0 {
		t.Fatal(p, warnings)
	}
}
func mustVersionBytes(t *testing.T, f *siteFixture, v designhall.DesignVersion) []byte {
	t.Helper()
	b, e := f.svc.VersionBytes(context.Background(), v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func mustIdentity(t *testing.T, f *siteFixture, user string) identity.User {
	t.Helper()
	u, e := identity.New(f.s).Get(context.Background(), f.users[user])
	if e != nil {
		t.Fatal(e)
	}
	return u
}

func TestSourceInvalidSiteSaveIsRefusedByActualSharedService(t *testing.T) {
	f := privateSite(t)
	h, e := designhallhttp.New(designhallhttp.Options{Service: f.svc, Resolve: f.h.o.Resolve, Policy: f.h.o.Policy, Validator: designhallhttp.ProductionValidator{}})
	if e != nil {
		t.Fatal(e)
	}
	body := `{"workspace_id":"w1","format":"otto-site","title":"Bad","content":"{\"type\":\"otto-site\",\"version\":1,\"pages\":[{\"id\":\"home\",\"sections\":[{\"id\":\"x\",\"block\":\"hero/fancy\"}]}]}"}`
	r := httptest.NewRequest("POST", "http://owned/api/v1/design/artifacts", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+f.tokens["root"])
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "unknown section block") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSiteHTTPStrictExtractionBeforeArtifactAndNoInventedRoutes(t *testing.T) {
	f := privateSite(t)
	for _, c := range []struct {
		method, path, body string
		status             int
	}{{"POST", "/design/artifacts/absent/export", `{"target":null}`, 422}, {"POST", "/design/artifacts/absent/export", `{"Target":"zip"}`, 422}, {"POST", "/design/artifacts/absent/export", `{"target":"zip","target":"local"}`, 422}, {"GET", "/design/artifacts/absent/preview?version=1&version=2", "", 400}, {"GET", "/design/artifacts/absent/preview?publish=1&publish=2", "", 400}, {"DELETE", "/design/artifacts/absent/preview", "", 405}, {"POST", "/design/artifacts/absent/import", "{}", 404}} {
		w := f.call("root", c.method, c.path, c.body)
		if w.Code != c.status {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
}
func TestSourcePinnedSetDefaultsStrictCaseAndScalarKinds(t *testing.T) {
	base := `{"role":"embed","uri":"otto://design/CARD","artifact_id":"CARD","version_id":"V1","seq":1,"title":"Card","policy":"follow_approved","missing":false}`
	pins := parsePinnedSet([]byte("[" + base + "]"))
	if pins == nil || len(*pins) != 1 || (*pins)[0].PosterPinned || (*pins)[0].PosterBlob != nil {
		t.Fatal(pins)
	}
	for _, raw := range []string{strings.Replace(base, `"role"`, `"Role"`, 1), strings.Replace(base, `"seq":1`, `"seq":1.0`, 1), strings.Replace(base, `"missing":false`, `"missing":null`, 1), strings.Replace(base, `"title":"Card"`, `"title":12`, 1)} {
		if parsePinnedSet([]byte("["+raw+"]")) != nil {
			t.Fatal(raw)
		}
	}
	if parsePinnedSet([]byte(`[]`)) == nil || parsePinnedSet([]byte(`null`)) != nil {
		t.Fatal("pin array distinctions")
	}
}
