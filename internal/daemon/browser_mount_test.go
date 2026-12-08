package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/browser"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func integratedBrowser(t *testing.T) *bootFixture {
	t.Helper()
	// This source boot override is authoritative. No operation in these tests
	// fetches a page, activates the parser, or discovers an installed browser.
	t.Setenv("OTTO_LIGHTPANDA_BIN", filepath.Join(t.TempDir(), "absent-lightpanda"))
	return integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Browser = privateBrowserAdapters(t)
		options.Secrets = secrets.NewFileStore(t.TempDir())
	})
}
func TestIntegratedBrowserMountedActualCRUDAndUnimplementedRoutes(t *testing.T) {
	f := integratedBrowser(t)
	const missing = "/api/v1/workspaces/missing/browser/tabs"
	status(t, call(t, f.app.handler, "GET", missing, "", "", nil), 401)
	owner, token := seedAccount(t, f, "mounted-browser-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Private mounted Browser", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/browser/"
	status(t, call(t, f.app.handler, "GET", base+"tabs", "", token, nil), 200)
	w := call(t, f.app.handler, "POST", base+"tabs", `{"url":"https://example.com/private"}`, token, nil)
	status(t, w, 200)
	var tab browser.Tab
	if e = json.Unmarshal(w.Body.Bytes(), &tab); e != nil || tab.ID == "" {
		t.Fatal(tab, e)
	}
	repo, _ := browser.NewTabsRepo(f.store)
	stored, ok, e := repo.Get(context.Background(), tab.ID)
	if e != nil || !ok || stored.WorkspaceID != ws.ID {
		t.Fatal(stored, e)
	}
	tabPath := "/api/v1/browser/tabs/" + tab.ID
	status(t, call(t, f.app.handler, "PATCH", tabPath, `{"title":"Private title"}`, token, nil), 200)
	// Defaulted annotation fields use the actual shared Serde extractor.
	w = call(t, f.app.handler, "POST", base+"annotations", `["https://example.com/private","p"]`, token, nil)
	status(t, w, 200)
	var mark browser.Annotation
	if e = json.Unmarshal(w.Body.Bytes(), &mark); e != nil || mark.ID == "" {
		t.Fatal(mark, e)
	}
	markPath := "/api/v1/browser/annotations/" + mark.ID
	status(t, call(t, f.app.handler, "GET", base+"annotations", "", token, nil), 200)
	status(t, call(t, f.app.handler, "PATCH", markPath, `{"comment":"Private note"}`, token, nil), 200)
	w = call(t, f.app.handler, "POST", base+"credentials", `{"domain":"example.com","username":"private","password":"private-password"}`, token, nil)
	status(t, w, 200)
	var credential browser.Credential
	if e = json.Unmarshal(w.Body.Bytes(), &credential); e != nil || credential.ID == "" || strings.Contains(w.Body.String(), "private-password") {
		t.Fatal(credential, e, w.Body.String())
	}
	credentialPath := "/api/v1/browser/credentials/" + credential.ID
	status(t, call(t, f.app.handler, "PATCH", credentialPath, `[]`, token, nil), 200)
	status(t, call(t, f.app.handler, "GET", base+"credentials", "", token, nil), 200)
	w = call(t, f.app.handler, "POST", credentialPath+"/reveal", `{"confirm":true}`, token, nil)
	status(t, w, 200)
	if w.Body.String() != `{"password":"private-password"}` {
		t.Fatal(w.Body.String())
	}
	for _, suffix := range []string{"page", "query"} {
		status(t, call(t, f.app.handler, "GET", base+suffix, "", token, nil), 400)
	}
	// The source Assist routes now mount their typed body extractors. Missing
	// required fields are422; the old workspace-level /send alias is still404.
	status(t, call(t, f.app.handler, "POST", base+"send", `{}`, token, nil), 404)
	for _, suffix := range []string{"ask", "summarize", "vault-save", "login"} {
		status(t, call(t, f.app.handler, "POST", base+suffix, `{}`, token, nil), 422)
	}
	status(t, call(t, f.app.handler, "DELETE", credentialPath, "", token, nil), 204)
	status(t, call(t, f.app.handler, "DELETE", markPath, "", token, nil), 204)
	status(t, call(t, f.app.handler, "DELETE", tabPath, "", token, nil), 204)
	status(t, call(t, f.app.handler, "GET", base+"tabs", "", token, nil), 200)
	status(t, call(t, f.app.handler, "PUT", base+"tabs", `{}`, token, nil), 405)
}
func TestIntegratedBrowserMountedHEADFeatureAndWorkspaceAxes(t *testing.T) {
	f := integratedBrowser(t)
	owner, _ := seedAccount(t, f, "mounted-browser-owner", true)
	viewer, token := seedAccount(t, f, "mounted-browser-viewer", false)
	repo := workspaces.New(f.store)
	ws, e := repo.Create(context.Background(), "Private viewer browser", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.SetMember(context.Background(), ws.ID, viewer.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	for _, cap := range []access.Capability{access.View, access.Edit} {
		if e = f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.Browser, Capability: cap}}); e != nil {
			t.Fatal(e)
		}
		for _, suffix := range []string{"tabs", "annotations"} {
			path := "/api/v1/workspaces/" + ws.ID + "/browser/" + suffix
			status(t, call(t, f.app.handler, "GET", path, "", token, nil), 200)
			w := call(t, f.app.handler, "HEAD", path, "", token, nil)
			want := 200
			if cap == access.View {
				want = 403
			}
			status(t, w, want)
			if w.Body.Len() != 0 {
				t.Fatal("HEAD body", w.Body.String())
			}
		}
	}
}
