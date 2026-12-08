package daemon

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/connectionsrepo"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegratedConnectionImportActualMountedRoutesAndSameService(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.Home = func() (string, bool) { return home, true }
	})
	u, token := seedAccount(t, f, "mounted-import-owner", true)
	_, nonroot := seedAccount(t, f, "mounted-import-admin", false)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Imports", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/connections/import/"
	for _, rt := range []struct{ method, action, body string }{{"GET", "sources", ""}, {"POST", "scan", `{"source":"mysql_workbench"}`}, {"POST", "create", `{"connections":[]}`}} {
		t.Run(rt.action, func(t *testing.T) {
			status(t, call(t, f.app.handler, rt.method, base+rt.action, rt.body, "", nil), 401)
		})
	}
	dir := filepath.Join(home, "Library/Application Support/MySQL/Workbench")
	if e = os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "connections.xml"), []byte(`<data><value type="object" struct-name="db.mgmt.Connection"><value key="name">Private Workbench</value><value key="parameterValues"><value key="hostName">fixture.invalid</value></value></value></data>`), 0600); e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "GET", base+"sources", "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"present":true`) {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.app.handler, "HEAD", base+"sources", "", token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD body")
	}
	w = call(t, f.app.handler, "POST", base+"scan", `{"source":"mysql_workbench"}`, token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "Private Workbench") {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "POST", base+"scan", `{}`, nonroot, nil), 403) // feature gate precedes JSON; root path follows below
	status(t, call(t, f.app.handler, "POST", base+"scan", `{}`, token, nil), 422)
	w = call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", `{"name":"original","kind":"mysql","params":{"host":"before","advanced":"keep"},"secret":"private-import-preserved","first_command":"select 1","environment":"prod","read_only":true}`, token, nil)
	status(t, w, 200)
	var saved connectionsrepo.Connection
	if e = json.Unmarshal(w.Body.Bytes(), &saved); e != nil {
		t.Fatal(e)
	}
	body := `{"connections":[{"name":"updated","kind":"mysql","params":{"host":"after"},"action":"update","target_id":"` + saved.ID + `"},{"name":"new","kind":"mysql","params":{"host":"new"}},{"name":"skipped","kind":"mysql","params":{},"action":"skip"},{"name":"bad","kind":"mysql","params":{},"action":"update","target_id":"missing"}]}`
	w = call(t, f.app.handler, "POST", base+"create", body, token, nil)
	status(t, w, 200)
	var result struct {
		Created, Updated []connectionsrepo.Connection
		Skipped          []string
		Failed           []struct{ Name, Error string }
	}
	if e = json.Unmarshal(w.Body.Bytes(), &result); e != nil {
		t.Fatal(e)
	}
	if len(result.Created) != 1 || len(result.Updated) != 1 || len(result.Skipped) != 1 || len(result.Failed) != 1 {
		t.Fatal(w.Body.String())
	}
	record := result.Updated[0]
	if record.SecretRef == nil || saved.SecretRef == nil || *record.SecretRef != *saved.SecretRef || record.FirstCommand == nil || *record.FirstCommand != "select 1" || record.Environment != connectionsrepo.Prod || !record.ReadOnly || !strings.Contains(string(record.Params), `"advanced":"keep"`) {
		t.Fatal("original credential service not preserved")
	}
	w = call(t, f.app.handler, "POST", "/api/v1/state/connections/export", `{"format":"json","scope":"all","include_passwords":true}`, token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "private-import-preserved") {
		t.Fatal("original exporter not sharing importer credentials")
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/scratch/connections/import/sources", "", token, nil), 404)
}
