package connectionshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func importFixture(t *testing.T) (*fixture, http.Handler, string) {
	t.Helper()
	f := setup(t)
	home := t.TempDir()
	h, e := f.h.(ImportProvider).ImportHTTP(home)
	if e != nil {
		t.Fatal(e)
	}
	return f, h, home
}
func importReq(h http.Handler, method, action, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1/workspaces/w/connections/import/"+action, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestSourceImportNonrootAdminCannotDiscoverOrImport(t *testing.T) {
	f, h, _ := importFixture(t)
	f.a.EffectiveUser.IsRoot = false
	for _, v := range []struct{ m, a, b string }{{"GET", "sources", ""}, {"POST", "scan", `{"source":"mysql_workbench"}`}, {"POST", "create", `{"connections":[],"section_id":null}`}} {
		w := importReq(h, v.m, v.a, v.b)
		if w.Code != 403 || !strings.Contains(w.Body.String(), "root must discover and provision native connection identities") {
			t.Fatalf("%s %d %s", v.a, w.Code, w.Body.String())
		}
	}
}
func TestSourceImportMixedBatchPreservesSavedCredentials(t *testing.T) {
	f, h, _ := importFixture(t)
	saved := create(t, f)
	body := `{"connections":[{"name":"new","kind":"postgres","params":{"host":"new"}},{"action":"update","target_id":"` + saved.ID + `","name":"updated","kind":"postgres","params":{"host":"after"}},{"action":"skip","name":"skipped","kind":"postgres","params":{}},{"action":"invalid","name":"failed","kind":"postgres","params":{}}]}`
	w := importReq(h, "POST", "create", body)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct {
		Created, Updated []connectionsrepo.Connection
		Skipped          []string
		Failed           []struct{ Name, Error string }
	}
	if e := json.Unmarshal(w.Body.Bytes(), &result); e != nil {
		t.Fatal(e)
	}
	if len(result.Created) != 1 || len(result.Updated) != 1 || len(result.Skipped) != 1 || result.Skipped[0] != "skipped" || len(result.Failed) != 1 || result.Failed[0].Error != "action must be create, update or skip" {
		t.Fatalf("batch %+v", result)
	}
	updated, e := f.repo.Get(context.Background(), saved.ID)
	if e != nil {
		t.Fatal(e)
	}
	if !sameJSON(updated.Params, json.RawMessage(`{"host":"after","user":"user"}`)) || !sameOptional(updated.SecretRef, saved.SecretRef) || !sameOptional(updated.FirstCommand, saved.FirstCommand) || updated.Environment != connectionsrepo.Prod || !updated.ReadOnly || updated.WorkspaceID != nil {
		t.Fatalf("preserved row %+v", updated)
	}
	raw, e := f.repo.ListVisible(context.Background(), "w")
	if e != nil || len(raw) != 2 {
		t.Fatal(len(raw), e)
	}
}
func TestImportBatchPerItemFailureAndSourceDefaults(t *testing.T) {
	f, h, _ := importFixture(t)
	saved := create(t, f)
	body := `{"connections":[{"name":"bad-create","target_id":"x","kind":"postgres","params":{}},{"name":"missing","action":"update","kind":"postgres","params":{}},{"name":"kind","action":"update","target_id":"` + saved.ID + `","kind":"mysql","params":{}},{"name":"keep","action":"skip","kind":"mysql","params":{}},{"name":"good","kind":"postgres","params":{"host":"fresh","host":"last"}}]}`
	w := importReq(h, "POST", "create", body)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var v struct {
		Failed  []struct{ Name, Error string }
		Created []connectionsrepo.Connection
		Skipped []string
	}
	json.Unmarshal(w.Body.Bytes(), &v)
	if len(v.Failed) != 3 || len(v.Created) != 1 || len(v.Skipped) != 1 || !strings.Contains(v.Failed[0].Error, "create must not include target_id") || !strings.Contains(v.Failed[1].Error, "update requires target_id") || !strings.Contains(v.Failed[2].Error, "import target kind does not match") || !sameJSON(v.Created[0].Params, json.RawMessage(`{"host":"last"}`)) {
		t.Fatalf("%s", w.Body.String())
	}
}
func TestImportExtractionAndScopesBeforeHomeScan(t *testing.T) {
	f, h, home := importFixture(t)
	if _, e := f.h.(ImportProvider).ImportHTTP(""); e == nil {
		t.Fatal("requires capturedHome")
	}
	p := filepath.Join(home, "Library/Application Support/MySQL/Workbench")
	os.MkdirAll(p, 0700)
	os.WriteFile(filepath.Join(p, "connections.xml"), []byte(`<data><value type="list" key="connection_list"/></data>`), 0600)
	w := importReq(h, "GET", "sources", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var st []struct {
		Source  string
		Present bool
		Count   *int
	}
	json.Unmarshal(w.Body.Bytes(), &st)
	if len(st) != 4 || !st[0].Present || st[0].Count == nil {
		t.Fatal(w.Body.String())
	}
	if w = importReq(h, "HEAD", "sources", ""); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.a.EffectiveUser.IsRoot = false
	f.p.deny["workspace:w:editor"] = true
	if w = importReq(h, "POST", "scan", `{}`); w.Code != 422 {
		t.Fatal("body must precede root", w.Code, w.Body.String())
	}
	f.p.deny["feature:edit"] = true
	if w = importReq(h, "POST", "scan", `{}`); w.Code != 403 || !strings.Contains(w.Body.String(), "feature:edit") {
		t.Fatal(w.Code, w.Body.String())
	}
	delete(f.p.deny, "feature:edit")
	f.a.MCPOnly = true
	if w = importReq(h, "GET", "sources", ""); w.Code != 403 || !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Code, w.Body.String())
	}
	f.a.MCPOnly = false
	f.a.Scope = &auth.SessionScope{}
	if w = importReq(h, "GET", "sources", ""); w.Code != 403 || !strings.Contains(w.Body.String(), "single session") {
		t.Fatal(w.Code, w.Body.String())
	}
	f.a.Scope = nil
	if w = importReq(h, "GET", "scan", ""); w.Code != 405 {
		t.Fatal(w.Code)
	}
}
func TestImportSameCredentialLockAndFreshActor(t *testing.T) {
	f, h, _ := importFixture(t)
	saved := create(t, f)
	underlying := f.h.(*handler)
	underlying.credentials.Lock()
	done := make(chan *httptest.ResponseRecorder, 1)
	body := `{"connections":[{"name":"updated","action":"update","target_id":"` + saved.ID + `","kind":"postgres","params":{"host":"new"}}]}`
	go func() { done <- importReq(h, "POST", "create", body) }()
	select {
	case <-done:
		t.Fatal("import bypassed same credential lock")
	case <-time.After(20 * time.Millisecond):
	}
	underlying.credentials.Unlock()
	select {
	case w := <-done:
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("import hung")
	}
	_, e := f.s.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='root'`)
	if e != nil {
		t.Fatal(e)
	}
	w := importReq(h, "POST", "create", `{"connections":[{"name":"denied","kind":"postgres","params":{"host":"x"}}]}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "root must provision native connection identities") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestOriginalImportReconciliationCreateUpdateSkipPreservesSecretAndReportsInvalidTarget(t *testing.T) {
	f, h, _ := importFixture(t)
	saved := conn(t, req(t, f, "POST", "/workspaces/w/connections", `{"name":"original","kind":"mysql","params":{"host":"before","advanced":"keep"},"secret":"fixture-only","first_command":"select 1","environment":"prod","read_only":true}`))
	body := `{"connections":[{"name":"updated","kind":"mysql","params":{"host":"after"},"action":"update","target_id":"` + saved.ID + `"},{"name":"new","kind":"mysql","params":{"host":"new"},"action":"create"},{"name":"skipped","kind":"mysql","params":{"host":"skip"},"action":"skip"},{"name":"invalid","kind":"mysql","params":{"host":"bad"},"action":"update","target_id":"missing"}]}`
	w := importReq(h, "POST", "create", body)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result importResult
	if e := json.Unmarshal(w.Body.Bytes(), &result); e != nil {
		t.Fatal(e)
	}
	if len(result.Created) != 1 {
		t.Fatal("created", len(result.Created))
	}
	if len(result.Updated) != 1 {
		t.Fatal("updated", len(result.Updated))
	}
	if len(result.Skipped) != 1 || result.Skipped[0] != "skipped" {
		t.Fatal("skipped", result.Skipped)
	}
	if len(result.Failed) != 1 {
		t.Fatal("failed", len(result.Failed))
	}
	updated, e := f.repo.Get(context.Background(), saved.ID)
	if e != nil {
		t.Fatal(e)
	}
	if !sameJSON(updated.Params, json.RawMessage(`{"host":"after","advanced":"keep"}`)) {
		t.Fatal("params", string(updated.Params))
	}
	if !sameOptional(updated.SecretRef, saved.SecretRef) {
		t.Fatal("secret changed")
	}
	if !sameOptional(updated.FirstCommand, saved.FirstCommand) {
		t.Fatal("first command changed")
	}
	if updated.Environment != connectionsrepo.Prod {
		t.Fatal("environment changed")
	}
	if !updated.ReadOnly {
		t.Fatal("read-only changed")
	}
	rows, e := f.repo.ListVisible(context.Background(), "w")
	if e != nil || len(rows) != 2 {
		t.Fatal("visible", len(rows), e)
	}
}
func TestImportTupleEnumPathAndInvalidJSONContracts(t *testing.T) {
	_, h, _ := importFixture(t)
	for _, body := range []string{`{"connections":null}`, `{"connections":[{"name":"x","kind":"mysql","params":{},"action":null}]}`, `{"connections":[{"name":"x","kind":"mysql"}]}`, `{"connections":[{"name":"x","kind":"mysql","params":{},"name":"dup"}]}`} {
		w := importReq(h, "POST", "create", body)
		if w.Code != 422 {
			t.Fatal(body, w.Code, w.Body.String())
		}
	}
	// Derived structs accept positional arrays and unit enum object forms.
	w := importReq(h, "POST", "create", `[[["skip",null,"tuple",{"mysql":null},{}]]]`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"skipped":["tuple"]`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = importReq(h, "POST", "scan", `{"source":{"mysql_workbench":null}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, id := range []string{"%FF", "w%2Fchild"} {
		r := httptest.NewRequest("GET", "/api/v1/workspaces/"+id+"/connections/import/sources", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if id == "%FF" {
			if w.Code != 400 || w.Body.String() != "Invalid URL: Invalid UTF-8 in `id`" {
				t.Fatal(w.Code, w.Body.String())
			}
		} else if w.Code != 200 {
			t.Fatal("encoded slash routed away", w.Code, w.Body.String())
		}
	}
}

func TestImportSourceFeatureRootAndWorkspaceOrder(t *testing.T) {
	f, h, _ := importFixture(t)
	f.p.calls = nil
	w := importReq(h, "GET", "sources", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if strings.Join(f.p.calls, ",") != "feature:view,workspace:w:editor" {
		t.Fatal(f.p.calls)
	}
	f.p.calls = nil
	w = importReq(h, "POST", "scan", `{"source":"dbeaver"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if strings.Join(f.p.calls, ",") != "feature:edit,workspace:w:editor" {
		t.Fatal(f.p.calls)
	}
	f.p.calls = nil
	w = importReq(h, "POST", "create", `{"connections":[]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if strings.Join(f.p.calls, ",") != "feature:edit,workspace:w:editor" {
		t.Fatal(f.p.calls)
	}
	f.a.EffectiveUser.Disabled = true
	f.p.calls = nil
	w = importReq(h, "GET", "sources", "")
	if w.Code != 403 || strings.Join(f.p.calls, ",") != "feature:view" {
		t.Fatal(w.Code, f.p.calls)
	}
	f.a.EffectiveUser.Disabled = false
	// Source imports check direct is_root, not require_root/root_authority.
	request := httptest.NewRequest("POST", "/api/v1/workspaces/w/connections/import/create", strings.NewReader(`{"connections":[]}`))
	request.Header.Set("Content-Type", "application/json")
	request = request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: true, RootWithheld: true}))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, request)
	if w.Code != 200 {
		t.Fatal("direct root identity was withheld incorrectly", w.Code, w.Body.String())
	}
}
