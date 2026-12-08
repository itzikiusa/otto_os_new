package libraryhttp

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/state/testfixture"
)

var fixturePool *testfixture.Pool

func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "otto-libraryhttp-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	p, err := testfixture.New(context.Background(), root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	fixturePool = p
	code := m.Run()
	p.Close()
	os.RemoveAll(root)
	os.Exit(code)
}

type fixture struct {
	s        *state.Store
	lib      *contextengine.Library
	h        http.Handler
	a        auth.Context
	env      map[string]string
	tmp      string
	guardErr error
	readonly bool
}

func setup(t *testing.T) *fixture {
	t.Helper()
	s, _, err := fixturePool.Clone(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixture{s: s, lib: contextengine.NewLibrary(t.TempDir()), env: map[string]string{"HOME": t.TempDir()}, tmp: t.TempDir()}
	for _, id := range []string{"root", "reader", "admin"} {
		if _, err = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES(?,?,'fixture',?,?,'2026-01-01T00:00:00Z')`, id, id, id, id == "root"); err != nil {
			t.Fatal(err)
		}
	}
	for _, g := range []struct {
		id  string
		cap access.Capability
	}{{"reader", access.View}, {"admin", access.Admin}} {
		if err = access.NewGrantsRepo(s).SetGrants(context.Background(), g.id, []access.Grant{{Feature: access.Skills, Capability: g.cap}}); err != nil {
			t.Fatal(err)
		}
	}
	f.as("root")
	f.h, err = New(Options{Library: f.lib, Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(s, f.guard), Env: f.lookup, TempDir: f.tmp})
	if err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *fixture) lookup(k string) (string, bool) { v, ok := f.env[k]; return v, ok }
func (f *fixture) as(id string) {
	u := identity.User{ID: id, IsRoot: id == "root"}
	f.a = auth.Context{RealUser: u, EffectiveUser: u}
}
func (f *fixture) guard(r *http.Request, a auth.Context, _ string) error {
	if f.guardErr != nil {
		return f.guardErr
	}
	if f.readonly && (a.ManagedSessionID != nil || a.MCPSessionID != nil) && r.Method != "GET" && r.Method != "HEAD" {
		return core.Error{Kind: core.Forbidden, Detail: "read-only"}
	}
	return nil
}
func call(f *fixture, method, path, body, media string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://fixture"+path, strings.NewReader(body))
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func js(f *fixture, method, path, body string) *httptest.ResponseRecorder {
	return call(f, method, path, body, "application/json")
}
func mustCode(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatal(w.Code, w.Body.String())
	}
}
func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}
func zipFixture(t *testing.T, entries [][2]string) string {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, entry := range entries {
		w, err := z.Create(entry[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(entry[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}
func TestRequiredActualDependenciesAndPolicy(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("missing dependencies accepted")
	}
	f := setup(t)
	if NewPolicy(f.s, nil) != nil {
		t.Fatal("nil host guard permitted")
	}
	f.guardErr = core.Error{Kind: core.Forbidden, Detail: "fixture policy"}
	mustCode(t, js(f, "POST", "/api/v1/library/skills", `{"name":"blocked"}`), 403)
	if f.lib.GetSkill("blocked") != nil {
		t.Fatal("denied before side effect")
	}
}
func TestLibraryCRUDUsesActualServiceAndOutsideWorkspacePermissions(t *testing.T) {
	f := setup(t)
	mustCode(t, js(f, "POST", "/api/v1/library/skills", `["method"]`), 200)
	mustCode(t, js(f, "POST", "/api/v1/library/skills", `{"name":"method"}`), 409)
	body := `{"body":"---\ndescription: first\ncategory: tests\nversion: 3\n---\nbody"}`
	mustCode(t, js(f, "PUT", "/api/v1/library/skills/method", body), 200)
	f.as("reader")
	w := call(f, "GET", "/api/v1/library/skills/method", "", "")
	mustCode(t, w, 200)
	if !strings.Contains(w.Body.String(), `"version":3`) {
		t.Fatal(w.Body.String())
	}
	mustCode(t, js(f, "PUT", "/api/v1/library/skills/method", `{"body":"blocked"}`), 403)
	f.as("admin")
	mustCode(t, js(f, "PUT", "/api/v1/library/skills/method", `{"body":false}`), 422)
	w = js(f, "PUT", "/api/v1/library/skills/method", `{"body":"blocked"}`)
	mustCode(t, w, 403)
	if !strings.Contains(w.Body.String(), "library writes require root") {
		t.Fatal(w.Body.String())
	}
	f.as("root")
	for _, kind := range []string{"souls", "context"} {
		mustCode(t, js(f, "PUT", "/api/v1/library/"+kind+"/entry", `{"body":"saved"}`), 200)
		mustCode(t, call(f, "GET", "/api/v1/library/"+kind, "", ""), 200)
		mustCode(t, call(f, "DELETE", "/api/v1/library/"+kind+"/entry", "", ""), 204)
		mustCode(t, call(f, "GET", "/api/v1/library/"+kind+"/entry", "", ""), 404)
		mustCode(t, call(f, "DELETE", "/api/v1/library/"+kind+"/missing", "", ""), 204)
	}
	if _, err := f.s.Reader.Exec(`SELECT 1 FROM workspace_members`); err != nil {
		t.Fatal(err)
	} // no workspace membership created or required
}
func TestAtomicCreateOnlyPathsCacheAndFileCaps(t *testing.T) {
	f := setup(t)
	mustCode(t, js(f, "POST", "/api/v1/library/skills", `{"name":"method"}`), 200)
	path := "/api/v1/library/skills/method/file"
	mustCode(t, js(f, "PUT", path, `{"path":"SKILL.md","content":"must not truncate","create_only":true}`), 409)
	if got := f.lib.GetSkill("method"); got == nil || strings.Contains(got.Body, "must not truncate") {
		t.Fatal(got)
	}
	mustCode(t, js(f, "PUT", path, `{"path":"SKILL.md","content":"---\ndescription: refreshed\n---\nbody"}`), 200)
	if got := f.lib.GetSkill("method"); got == nil || got.Description != "refreshed" {
		t.Fatal(got)
	}
	mustCode(t, js(f, "PUT", path, `{"path":"scripts/new.sh","content":"first","create_only":true}`), 200)
	mustCode(t, js(f, "PUT", path, `{"path":"scripts/new.sh","content":"second","create_only":true}`), 409)
	mustCode(t, js(f, "PUT", path, `{"path":"../escape","content":"no"}`), 400)
	mustCode(t, call(f, "GET", path+"?path=../escape", "", ""), 404)
	mustCode(t, call(f, "DELETE", path+"?path=SKILL.md", "", ""), 400)
	mustCode(t, js(f, "PUT", "/api/v1/library/skills/missing/file", `{"path":"x","content":"y"}`), 404)
	mustCode(t, call(f, "GET", "/api/v1/library/skills/missing/files", "", ""), 404)
	mustCode(t, call(f, "DELETE", "/api/v1/library/skills/missing/file?path=absent", "", ""), 204)
	raw, _ := json.Marshal(map[string]string{"path": "too-large", "content": strings.Repeat("x", 2*1024*1024)})
	mustCode(t, js(f, "PUT", path, string(raw)), 413)
	writeFixture(t, filepath.Join(f.lib.Root, "skills", "method", "large.txt"), strings.Repeat("a", 2*1024*1024+17))
	w := call(f, "GET", path+"?path=large.txt", "", "")
	mustCode(t, w, 200)
	var file struct{ Content string }
	if err := json.Unmarshal(w.Body.Bytes(), &file); err != nil || len(file.Content) != 2*1024*1024 {
		t.Fatal(len(file.Content), err)
	}
}
func TestQueryAndJSONExtractorOrder(t *testing.T) {
	f := setup(t)
	f.as("admin")
	mustCode(t, call(f, "DELETE", "/api/v1/library/skills/unknown/file", "", ""), 400)
	mustCode(t, call(f, "DELETE", "/api/v1/library/skills/unknown/file?path=x&path=y", "", ""), 400)
	mustCode(t, call(f, "DELETE", "/api/v1/library/skills/unknown/file?path=x&unknown=%GG", "", ""), 403)
	for _, body := range []string{`{}`, `{"Body":"x"}`, `{"body":"x","body":"y"}`} {
		mustCode(t, js(f, "PUT", "/api/v1/library/souls/name", body), 422)
	}
	mustCode(t, js(f, "PUT", "/api/v1/library/souls/name", `{"body":"\ud800"}`), 400)
	mustCode(t, call(f, "PUT", "/api/v1/library/souls/name", `{"body":"x"}`, "text/plain"), 415)
	session := "agent"
	f.a.ManagedSessionID = &session
	mustCode(t, js(f, "PUT", "/api/v1/library/souls/name", `{`), 403)
}
func TestRawZIPImportLimitPartialFailureAndMultipartBytes(t *testing.T) {
	f := setup(t)
	path := "/api/v1/library/skills/import"
	raw := zipFixture(t, [][2]string{{"wrapper/SKILL.md", "body"}, {"wrapper/scripts/run.sh", "echo fixture"}})
	mustCode(t, call(f, "POST", path, raw, ""), 200)
	if f.lib.GetSkill("wrapper") == nil {
		t.Fatal("raw ZIP not persisted")
	}
	mustCode(t, call(f, "POST", path+"?name=renamed", raw, "application/octet-stream"), 200)
	mustCode(t, call(f, "POST", path+"?name=a&name=b", raw, "application/zip"), 400)
	mustCode(t, call(f, "POST", path, "", ""), 400)
	mustCode(t, call(f, "POST", path, "not zip", "application/zip"), 500)
	mustCode(t, call(f, "POST", path, zipFixture(t, [][2]string{{"readme", "no skill"}}), "application/zip"), 500)
	partial := zipFixture(t, [][2]string{{"partial/SKILL.md", "written before failure"}, {"../outside", "unsafe"}})
	mustCode(t, call(f, "POST", path, partial, "application/zip"), 500)
	if s := f.lib.GetSkill("partial"); s == nil || s.Body != "written before failure" {
		t.Fatal("source partial write was hidden", s)
	}
	var multipartBody bytes.Buffer
	mw := multipart.NewWriter(&multipartBody)
	field, err := mw.CreateFormFile("file", "skill.zip")
	if err != nil {
		t.Fatal(err)
	}
	field.Write([]byte(raw))
	mw.Close()
	// Source zip9.0.4 detects archive offsets and permits trailing bytes.
	// The handler still treats this as raw bytes; it does not parse MIME.
	mustCode(t, call(f, "POST", path, multipartBody.String(), mw.FormDataContentType()), 200)
	mustCode(t, call(f, "POST", path, "arbitrary prefix"+raw+"arbitrary suffix", "text/plain"), 200)
	var invalidMultipart bytes.Buffer
	invalidWriter := multipart.NewWriter(&invalidMultipart)
	invalidField, err := invalidWriter.CreateFormFile("file", "not-a-zip.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = invalidField.Write([]byte("not a ZIP archive")); err != nil {
		t.Fatal(err)
	}
	if err = invalidWriter.Close(); err != nil {
		t.Fatal(err)
	}
	mustCode(t, call(f, "POST", path, invalidMultipart.String(), invalidWriter.FormDataContentType()), 500)
	f.as("admin")
	mustCode(t, call(f, "POST", path, strings.Repeat("x", 2*1024*1024+1), "application/zip"), 413)
}
func TestStaticImportAndDecodedNamesHeadAndMethodBoundaries(t *testing.T) {
	f := setup(t)
	mustCode(t, js(f, "POST", "/api/v1/library/skills", `{"name":"import"}`), 200)
	w := call(f, "GET", "/api/v1/library/skills/import", "", "")
	mustCode(t, w, 405)
	if w.Header().Get("Allow") != "POST" {
		t.Fatal(w.Header())
	}
	mustCode(t, call(f, "GET", "/api/v1/library/skills/%69mport", "", ""), 200)
	w = call(f, "HEAD", "/api/v1/library/skills/%69mport", "", "")
	mustCode(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Body.String(), w.Header())
	}
	mustCode(t, call(f, "GET", "/api/v1/library/Skills", "", ""), 404)
	mustCode(t, call(f, "GET", "/api/v1/library/skills/%FF", "", ""), 400)
}
func TestProviderSkillsActualEnvironmentAndReadOnlyViews(t *testing.T) {
	f := setup(t)
	home := f.env["HOME"]
	custom := t.TempDir()
	f.env["CODEX_HOME"] = custom
	for _, entry := range []struct{ dir, name string }{{filepath.Join(home, ".claude"), "claude_skill"}, {custom, "codex_skill"}, {filepath.Join(home, ".gemini"), "agy_skill"}} {
		writeFixture(t, filepath.Join(entry.dir, "skills", entry.name, "SKILL.md"), "---\ndescription: viewed\n---\nbody")
		writeFixture(t, filepath.Join(entry.dir, "skills", entry.name, "asset.txt"), "asset")
	}
	f.as("reader")
	w := call(f, "GET", "/api/v1/library/provider-skills", "", "")
	mustCode(t, w, 200)
	var rows []struct{ Provider, Name, Category string }
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 3 || rows[0].Provider != "agy" || rows[0].Category != "provider" {
		t.Fatal(rows, err)
	}
	mustCode(t, call(f, "GET", "/api/v1/library/provider-skills/agy/agy_skill", "", ""), 200)
	mustCode(t, call(f, "GET", "/api/v1/library/provider-skills/gemini/agy_skill", "", ""), 404)
	w = call(f, "GET", "/api/v1/library/provider-skills/codex/codex_skill/file?path=%20asset.txt%20", "", "")
	mustCode(t, w, 200)
	if !strings.Contains(w.Body.String(), `"path":" asset.txt "`) || !strings.Contains(w.Body.String(), `"content":"asset"`) {
		t.Fatal(w.Body.String())
	}
	mustCode(t, call(f, "GET", "/api/v1/library/provider-skills/codex/codex_skill/file?path=../escape", "", ""), 404)
	delete(f.env, "HOME")
	w = call(f, "GET", "/api/v1/library/provider-skills", "", "")
	mustCode(t, w, 200)
	if w.Body.String() != "[]" {
		t.Fatal("source requires HOME even for CODEX_HOME", w.Body.String())
	}
}
func TestSkillDeleteOnlyCleansManifestOwnedProviderCopies(t *testing.T) {
	f := setup(t)
	if err := f.lib.PutSkill("method", "library body"); err != nil {
		t.Fatal(err)
	}
	home := f.env["HOME"]
	owned := filepath.Join(home, ".claude", "skills")
	unmanaged := filepath.Join(home, ".codex", "skills")
	for _, dir := range []string{owned, unmanaged} {
		writeFixture(t, filepath.Join(dir, "method", "SKILL.md"), "provider body")
	}
	if err := contextengine.WriteManifest(owned, []string{"method"}); err != nil {
		t.Fatal(err)
	}
	mustCode(t, call(f, "DELETE", "/api/v1/library/skills/method", "", ""), 204)
	if _, err := os.Stat(filepath.Join(owned, "method")); !os.IsNotExist(err) {
		t.Fatal("managed copy retained", err)
	}
	if _, err := os.Stat(filepath.Join(unmanaged, "method", "SKILL.md")); err != nil {
		t.Fatal("unmanaged copy removed", err)
	}
	names, err := contextengine.ReadManifestChecked(owned)
	if err != nil || len(names) != 0 {
		t.Fatal(names, err)
	}
	if err = f.lib.PutSkill("method", "library again"); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(owned, ".otto-managed.json"), `{"skills":[null]}`)
	mustCode(t, call(f, "DELETE", "/api/v1/library/skills/method", "", ""), 204)
	if f.lib.GetSkill("method") != nil {
		t.Fatal("cleanup failure rolled library deletion back")
	}
}
func TestScopedCredentialAndFeatureFences(t *testing.T) {
	f := setup(t)
	session := "agent"
	f.a.ManagedSessionID = &session
	mustCode(t, call(f, "GET", "/api/v1/library/skills", "", ""), 200)
	mustCode(t, js(f, "POST", "/api/v1/library/skills", `{"name":"blocked"}`), 403)
	f.as("reader")
	f.a.MCPOnly = true
	mustCode(t, call(f, "GET", "/api/v1/library/skills", "", ""), 403)
	f.as("reader")
	f.a.Scope = &auth.SessionScope{SessionID: "session"}
	mustCode(t, call(f, "GET", "/api/v1/library/skills", "", ""), 403)
	f.as("reader")
	f.a.Scope = &auth.SessionScope{SessionID: "session", OTPPending: true}
	mustCode(t, call(f, "GET", "/api/v1/library/skills", "", ""), 403)
}

func TestHeadDropsExtractorErrorBodiesAndKeepsRepresentationLength(t *testing.T) {
	f := setup(t)
	for _, path := range []string{"/api/v1/library/skills/missing/file", "/api/v1/library/skills/%FF"} {
		w := call(f, "HEAD", path, "", "")
		mustCode(t, w, 400)
		if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
			t.Fatal("source MethodRouter suppresses HEAD rejection bodies", path, w.Body.String(), w.Header())
		}
	}
}

func TestConcurrentCreateOnlyHasOneWinnerAndPreservesItsBytes(t *testing.T) {
	f := setup(t)
	if err := f.lib.PutSkill("method", "body"); err != nil {
		t.Fatal(err)
	}
	type result struct {
		code          int
		body, content string
	}
	results := make(chan result, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		content := fmt.Sprintf("winner-%d", i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			raw, _ := json.Marshal(map[string]any{"path": "new.txt", "content": content, "create_only": true})
			w := js(f, "PUT", "/api/v1/library/skills/method/file", string(raw))
			results <- result{w.Code, w.Body.String(), content}
		}()
	}
	wg.Wait()
	close(results)
	winner := ""
	for r := range results {
		switch r.code {
		case 200:
			if winner != "" {
				t.Fatal("multiple create winners")
			}
			winner = r.content
		case 409:
		default:
			t.Fatal(r.code, r.body)
		}
	}
	if winner == "" {
		t.Fatal("no create winner")
	}
	raw, err := os.ReadFile(filepath.Join(f.lib.Root, "skills", "method", "new.txt"))
	if err != nil || string(raw) != winner {
		t.Fatal(string(raw), winner, err)
	}
}
