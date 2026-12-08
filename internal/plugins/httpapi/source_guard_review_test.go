package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
)

func TestPluginSourceProtectedFallbackBeforeMethod(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"/api/v1/plugins", "/api/v1/plugin-admin", "/api/v1/plugin-admin/install", "/api/v1/plugin-admin/sample/enable", "/api/v1/users/" + f.member + "/plugin-grants"} {
		r := httptest.NewRequest("PURGE", p, nil)
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Errorf("%s: got %d, source requires401 before405", p, w.Code)
		}
	}
}

func TestPluginSourceAdminFeaturePrecedesHandlerRoot(t *testing.T) {
	f := newFixture(t)
	if err := f.grants.SetGrants(context.Background(), f.member, []access.Grant{{Feature: access.Settings, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	request := func(method, path string) int {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", "Bearer "+f.memberToken)
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		return w.Code
	}
	if got := request("PURGE", "/api/v1/plugin-admin"); got != 405 {
		t.Errorf("authorized fallback called handler root gate: %d", got)
	}
	if got := request("GET", "/api/v1/plugin-admin"); got != 403 {
		t.Errorf("actual admin handler must still require root: %d", got)
	}
	if err := f.grants.SetGrants(context.Background(), f.member, []access.Grant{{Feature: access.Settings, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/api/v1/plugin-admin", nil)
	r.Header.Set("Authorization", "Bearer "+f.memberToken)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires settings:admin") {
		t.Errorf("source feature denial: %d %s", w.Code, w.Body.String())
	}
}

func TestPluginSourceManagedRootMayReadButNotAdminWrite(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES('source-read','ws','agent','shell','Fixture','running','/tmp',?,?,?,'{"read_only":true}')`, f.root, now, now); err != nil {
		t.Fatal(err)
	}
	token, _, err := f.tokens.IssueSessionAPIToken(context.Background(), f.root, "source-read")
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "HEAD"} {
		r := httptest.NewRequest(method, "/api/v1/plugin-admin", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Errorf("source read %s rejected: %d %s", method, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("PURGE", "/api/v1/plugin-admin", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("agent admin write escaped credential-class gate: %d", w.Code)
	}
}
