package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/backup/archive"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

// Application dispatch only: no separately composed backup handler. The current
// missing mount must fail 404 before the coordinator installs the real helper.
func TestIntegratedBackupMountedSourceBindingsAndActualSettings(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	_, token := seedAccount(t, f, "mounted-backup-owner", true)
	for _, rt := range []struct{ method, path string }{
		{"GET", "/settings/export"}, {"POST", "/settings/import"}, {"GET", "/state/backup"}, {"POST", "/state/restore"}, {"GET", "/state/archive"}, {"POST", "/state/archive/preview"}, {"POST", "/state/archive/restore"},
		{"POST", "/state/git/status"}, {"POST", "/state/git/preview"}, {"POST", "/state/git/export"}, {"POST", "/state/git/commit"}, {"POST", "/state/git/sync"}, {"POST", "/state/git/restore/preview"}, {"POST", "/state/git/restore"}, {"GET", "/state/connections/export/formats"}, {"POST", "/state/connections/export"},
	} {
		t.Run(rt.path, func(t *testing.T) { status(t, call(t, f.app.handler, rt.method, "/api/v1"+rt.path, "", "", nil), 401) })
	}
	w := call(t, f.app.handler, "POST", "/api/v1/settings/import", `{"settings":{"backup_mount_fixture":"private-value"}}`, token, nil)
	status(t, w, 200)
	w = call(t, f.app.handler, "GET", "/api/v1/state/backup", "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "backup_mount_fixture") || !strings.Contains(w.Body.String(), "private-value") {
		t.Fatal(w.Body.String())
	}
	head := call(t, f.app.handler, "HEAD", "/api/v1/state/backup", "", token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 {
		t.Fatal("mounted HEAD body written")
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/state/git/commit", `{}`, token, nil), 422) // no Git execution
	status(t, call(t, f.app.handler, "GET", "/api/v1/state/connections/export/formats", "", token, nil), 200)
}

func TestIntegratedBackupMountedArchiveAndOriginalCredentialService(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	u, token := seedAccount(t, f, "mounted-archive-owner", true)
	w := call(t, f.app.handler, "GET", "/api/v1/state/archive", "", token, nil)
	status(t, w, 200)
	a, err := archive.ParseArchiveJSON(w.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	a.Records = map[string][]archive.Row{"settings": {{"key": "mounted_archive_added", "value_json": "true"}}}
	a.Roots = []archive.Root{}
	a.Files = []archive.File{}
	raw, err := a.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	w = call(t, f.app.handler, "POST", "/api/v1/state/archive/preview", `{"archive":`+string(raw)+`,"conflicts":"abort"}`, token, nil)
	status(t, w, 200)
	var preview archive.RestorePreview
	if err = json.Unmarshal(w.Body.Bytes(), &preview); err != nil || !preview.CanRestore {
		t.Fatal(w.Body.String(), err)
	}
	request, _ := json.Marshal(map[string]any{"archive": json.RawMessage(raw), "conflicts": "abort", "preview_token": preview.PreviewToken, "confirm": true})
	w = call(t, f.app.handler, "POST", "/api/v1/state/archive/restore", string(request), token, nil)
	status(t, w, 200)
	var restored string
	if err = f.store.Reader.QueryRow(`SELECT value_json FROM settings WHERE key='mounted_archive_added'`).Scan(&restored); err != nil || restored != "true" {
		t.Fatal(restored, err)
	}
	ws, err := workspaces.New(f.store).Create(context.Background(), "Private exports", t.TempDir(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	w = call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", `{"name":"Private mounted DB","kind":"mysql","params":{"host":"fixture.example.test"},"secret":"private-mounted-export-password"}`, token, nil)
	status(t, w, 200)
	for _, include := range []bool{false, true} {
		body := `{"format":"json","scope":"all","include_passwords":false}`
		if include {
			body = strings.Replace(body, "false", "true", 1)
		}
		w = call(t, f.app.handler, "POST", "/api/v1/state/connections/export", body, token, nil)
		status(t, w, 200)
		if strings.Contains(w.Body.String(), "private-mounted-export-password") != include {
			t.Fatal("actual existing credential service not honored")
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Header())
		}
	}
}
