package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/audit"
	"otto/internal/settings"
)

func TestIntegratedDaemonSettingsSourceRoutesAndEffects(t *testing.T) {
	f, token, _ := productMountedFixture(t)
	status(t, call(t, f.app.handler, "GET", "/api/v1/settings", "", "", nil), 401)
	_, ordinary := seedAccount(t, f, "settings-ordinary", false)
	status(t, call(t, f.app.handler, "GET", "/api/v1/settings", "", ordinary, nil), 403)
	w := call(t, f.app.handler, "GET", "/api/v1/settings", "", token, nil)
	status(t, w, 200)
	var before map[string]json.RawMessage
	if e := json.Unmarshal(w.Body.Bytes(), &before); e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "PUT", "/api/v1/settings", `{"session_persistence":false,"manual_idle_suspend_secs":14400,"providers":{"settings-private":{"cmd":"/private/absent/never-execute","args":[]}},"agent_skip_permissions":false}`, token, nil)
	status(t, w, 200)
	var after map[string]json.RawMessage
	if e := json.Unmarshal(w.Body.Bytes(), &after); e != nil {
		t.Fatal(e)
	}
	if string(after["session_persistence"]) != "false" || string(after["manual_idle_suspend_secs"]) != "14400" {
		t.Fatal(string(w.Body.Bytes()))
	}
	if name, ok := f.app.sessions.ProviderProgram("settings-private"); !ok || name != "/private/absent/never-execute" {
		t.Fatal(name, ok)
	}
	for k, v := range before {
		if k != "providers" && k != "agent_skip_permissions" && k != "session_persistence" && k != "manual_idle_suspend_secs" && string(v) != string(after[k]) {
			t.Fatal("untouched setting lost", k)
		}
	}
	w = call(t, f.app.handler, "HEAD", "/api/v1/settings", "", token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Body.String(), w.Header())
	}
	w = call(t, f.app.handler, "PUT", "/api/v1/settings", `{"must_not_commit":true,"kubeconfig_exec_plugins":["sh"]}`, token, nil)
	status(t, w, 400)
	v, e := settings.New(f.store).Get(context.Background(), "must_not_commit")
	if e != nil || v != nil {
		t.Fatal(string(v), e)
	}
	w = call(t, f.app.handler, "PUT", "/api/v1/settings", `{"kubeconfig_exec_plugins":null}`, token, nil)
	status(t, w, 400)
	w = call(t, f.app.handler, "PUT", "/api/v1/settings", `{"kubeconfig_exec_plugins":[null]}`, token, nil)
	status(t, w, 400)
	action := "settings.change"
	rows, e := audit.New(f.store).List(context.Background(), audit.AuditLogQuery{Action: &action})
	if e != nil || len(rows) != 1 || rows[0].Target == nil || *rows[0].Target != "agent_skip_permissions,manual_idle_suspend_secs,providers,session_persistence" {
		t.Fatal(rows, e)
	}
	if rows[0].Detail == nil || strings.Contains(string(*rows[0].Detail), "never-execute") {
		t.Fatal("audit captured values", rows[0])
	}
}
func TestIntegratedDaemonSettingsSourceExtraction(t *testing.T) {
	f, token, _ := productMountedFixture(t)
	for _, tc := range []struct {
		body string
		code int
	}{{`[]`, 422}, {`null`, 422}, {`{"bad":1e999}`, 400}, {`{`, 400}} {
		status(t, call(t, f.app.handler, "PUT", "/api/v1/settings", tc.body, token, nil), tc.code)
	}
}

func TestIntegratedDaemonSettingsRejectedTransactionDoesNotApplyEffects(t *testing.T) {
	f, token, _ := productMountedFixture(t)
	status(t, call(t, f.app.handler, "PUT", "/api/v1/settings", `{"disabled_providers":["claude"]}`, token, nil), 200)
	for _, name := range f.app.sessions.ProviderNames() {
		if name == "claude" {
			t.Fatal("valid exclusion not applied")
		}
	}
	status(t, call(t, f.app.handler, "PUT", "/api/v1/settings", `{"disabled_providers":["claude",null]}`, token, nil), 200)
	visible := false
	for _, name := range f.app.sessions.ProviderNames() {
		visible = visible || name == "claude"
	}
	if !visible {
		t.Fatal("malformed source Vec must clear exclusions")
	}
	_, e := f.store.Writer.ExecContext(context.Background(), `CREATE TRIGGER private_settings_abort BEFORE INSERT ON settings WHEN NEW.key='zz_fail' BEGIN SELECT RAISE(ABORT,'private atomic fixture'); END`)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "PUT", "/api/v1/settings", `{"providers":{"must-not-apply":{"cmd":"/private/absent/never-execute","args":[]}},"zz_fail":true}`, token, nil), 500)
	if _, ok := f.app.sessions.ProviderProgram("must-not-apply"); ok {
		t.Fatal("failed transaction applied provider registry")
	}
	raw, e := settings.New(f.store).Get(context.Background(), "providers")
	if e != nil || raw != nil {
		t.Fatal("failed transaction committed preceding key", string(raw), e)
	}
	action := "settings.change"
	rows, e := audit.New(f.store).List(context.Background(), audit.AuditLogQuery{Action: &action})
	if e != nil || len(rows) != 2 {
		t.Fatal("failed transaction audited success", rows, e)
	}
}

func TestIntegratedDaemonSettingsUnknownMethodContract(t *testing.T) {
	f, token, _ := productMountedFixture(t)
	// Source Router::route_layer protects the method fallback before 405.
	status(t, call(t, f.app.handler, "PURGE", "/api/v1/settings", "", "", nil), 401)
	w := call(t, f.app.handler, "PURGE", "/api/v1/settings", "", token, nil)
	status(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD,PUT" {
		t.Fatal("source settings method contract", w.Header())
	}
}
