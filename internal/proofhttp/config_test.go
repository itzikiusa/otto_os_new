package proofhttp

import (
	"strings"
	"testing"
)

func TestActualProofHTTPRepoPolicyAndPRCheck(t *testing.T) {
	f := actualHTTPFixture(t)
	if _, err := f.store.Writer.Exec(`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('repo','ws','private','/private/repo','2026-10-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/repos/repo/proof-config"
	w := f.request(t, "viewer", "GET", path, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"repo_id":"repo"`) || strings.Contains(w.Body.String(), `"config"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "viewer", "PUT", path, `{"require_ci":true}`)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "editor", "PUT", path, `{"require_ci":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"require_ci":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "editor", "PUT", path, `{"require_ci":null}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := newHTTPPack(t, f, "manual", "prcheck")
	base := "/api/v1/proof-packs/" + id
	w = f.request(t, "editor", "POST", base+"/pr-check", `{"title":"Fix the bug","description":"All tests pass now and CI is green."}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"failed"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	var count int
	if err := f.store.Reader.QueryRow(`SELECT count(*) FROM proof_artifacts WHERE proof_pack_id=? AND kind='pr_check'`, id).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if _, err := f.store.Writer.Exec(`UPDATE repos SET proof_config_json='null' WHERE id='repo'`); err != nil {
		t.Fatal(err)
	}
	w = f.request(t, "viewer", "GET", path, "")
	if w.Code != 500 || !strings.Contains(w.Body.String(), "bad proof_config_json") {
		t.Fatal(w.Code, w.Body.String())
	}
}
