package backuphttp

import (
	"encoding/json"
	"otto/internal/backup/connectionexport"
	"testing"
)

func TestSourceSelectedWorkspacesIncludeGlobalsButNeverOtherWorkspaces(t *testing.T) {
	f := setup(t)
	for _, id := range []string{"a", "b"} {
		if _, err := f.store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES(?,?,?,'2026-10-24T00:00:00Z')`, id, id, "/private/"+id); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		id        string
		workspace any
	}{{"global", nil}, {"selected", "a"}, {"other", "b"}} {
		if _, err := f.store.Writer.Exec(`INSERT INTO connections(id,name,kind,params_json,workspace_id,created_by,created_at) VALUES(?,?,'mysql','{"host":"fixture.example.test"}',?,?,'2026-10-24T00:00:00Z')`, c.id, c.id, c.workspace, f.root.ID); err != nil {
			t.Fatal(err)
		}
	}
	w := request(t, f, "POST", "/state/connections/export", `{"format":"json","scope":"workspaces","workspace_ids":["a"]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result connectionexport.Result
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.ExportedConnections != 2 || len(result.Files) != 1 {
		t.Fatal(result)
	}
	var exported struct {
		Connections []struct {
			ID string `json:"id"`
		} `json:"connections"`
	}
	if err := json.Unmarshal([]byte(result.Files[0].Content), &exported); err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, row := range exported.Connections {
		ids[row.ID] = true
	}
	for _, id := range []string{"global", "selected"} {
		if !ids[id] {
			t.Fatal("included profile missing", id)
		}
	}
	if ids["other"] {
		t.Fatal("other workspace escaped scope")
	}
	if w = request(t, f, "POST", "/state/connections/export", `{"format":"json","scope":"all","workspace_ids":["a"]}`); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSourcePasswordExportIsExplicitAndUnknownOptionsRejected(t *testing.T) {
	f := setup(t)
	if err := f.secret.Put("scope-default-fixture", "default-option-fixture-password"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.Exec(`INSERT INTO connections(id,name,kind,params_json,secret_ref,created_by,created_at) VALUES('default-option','Default option','mysql','{"host":"fixture.example.test"}','scope-default-fixture',?,'2026-10-24T00:00:00Z')`, f.root.ID); err != nil {
		t.Fatal(err)
	}
	w := request(t, f, "POST", "/state/connections/export", `{"format":"json","scope":"all"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result connectionexport.Result
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.ContainsPasswords {
		t.Fatal("omitted include_passwords became true")
	}
	if w = request(t, f, "POST", "/state/connections/export", `{"format":"json","scope":"all","passwords":true}`); w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
}
