package daemon

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/secrets"
	"otto/internal/state"
)

// A custom SecretStore deliberately supplies no native administration Control.
// The actual app must route this source404, rather than a missing-route404.
// The selected private FileStore is shared; this fixture never opens Keychain.
func TestSecretsAdminActualAppCustomStoreIsMountedUnsupported(t *testing.T) {
	selected := secrets.NewFileStore(t.TempDir())
	if e := selected.Put("private-admin-reference", "private-admin-value"); e != nil {
		t.Fatal("private seed failed")
	}
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = selected })
	_, token := seedAccount(t, f, "private-secrets-root", true)
	if f.app.share == nil || f.app.share.secrets == nil || f.app.share.control != nil || f.app.automation.secrets != selected {
		t.Fatal("actual selected-store/control composition differs")
	}
	path := "/api/v1/admin/secrets/status"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	response := call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, response, 404)
	var problem struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if e := json.Unmarshal(response.Body.Bytes(), &problem); e != nil || problem.Code != "not_found" || problem.Message != "not found: this daemon has no managed secret store" {
		t.Fatal("mounted unsupported response changed", response.Code, e)
	}
	if strings.Contains(response.Body.String(), "private-admin-reference") || strings.Contains(response.Body.String(), "private-admin-value") {
		t.Fatal("private secret material exposed")
	}
	head := call(t, f.app.handler, "HEAD", path, "", token, nil)
	status(t, head, 404)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(response.Body.Len()) {
		t.Fatal("source HEAD shape changed")
	}
	unknown := call(t, f.app.handler, "GET", "/api/v1/admin/secrets/not-a-route", "", token, nil)
	status(t, unknown, 404)
	if strings.Contains(unknown.Body.String(), "this daemon has no managed secret store") {
		t.Fatal("unknown route confused with mounted unsupported backend")
	}
	for _, path := range []string{"/api/v1/admin/secrets/secure", "/api/v1/admin/secrets/reset-store"} {
		status(t, call(t, f.app.handler, "POST", path, `{"confirm":"bad"}`, token, nil), 422)
		status(t, call(t, f.app.handler, "POST", path, `{"confirm":false}`, token, nil), 400)
		response := call(t, f.app.handler, "POST", path, `{"confirm":true}`, token, nil)
		status(t, response, 404)
		if !strings.Contains(response.Body.String(), "this daemon has no managed secret store") {
			t.Fatal("confirmed administration bypassed selected missingControl semantics")
		}
	}
	var audits int
	if e := f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE action LIKE 'secrets.%'`).Scan(&audits); e != nil || audits != 0 {
		t.Fatal("unsupported/confirmation attempts invented audits", audits, e)
	}
	if _, ok, e := selected.Get("private-admin-reference"); e != nil || !ok {
		t.Fatal("unsupported administration changed selected private store")
	}
	f.app.Close()
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), 503)
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed SQLite closed", e)
	}
}

func TestSecretsAdminActualAppSettingsAndRootChecksPrecedeMissingControl(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	user, token := seedAccount(t, f, "private-secrets-nonroot", false)
	for _, path := range []string{"/api/v1/admin/secrets/status", "/api/v1/admin/secrets/secure", "/api/v1/admin/secrets/reset-store"} {
		method, body := "GET", ""
		if path != "/api/v1/admin/secrets/status" {
			method, body = "POST", `{"confirm":true}`
		}
		status(t, call(t, f.app.handler, method, path, body, token, nil), 403)
	}
	if e := f.app.grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.Settings, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/admin/secrets/secure", `{"confirm":"bad"}`, token, nil), 422)
	status(t, call(t, f.app.handler, "GET", "/api/v1/admin/secrets/status", "", token, nil), 403)
}
