package proofhttp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestActualLegacyHTTPWorkspaceRolesAndOptInSnapshots(t *testing.T) {
	f := actualHTTPFixture(t)
	for _, query := range []string{`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('repo','ws','private','/private/repo','2026-10-01T00:00:00Z')`, `INSERT INTO pr_reviews(id,repo_id,pr_number,created_at) VALUES('rev','repo',7,'2026-10-01T00:00:00Z')`} {
		if _, err := f.store.Writer.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	base := "/api/v1/reviews/rev/proof-pack"
	w := f.request(t, "viewer", "GET", base, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"total":0`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "viewer", "POST", base+"/export", "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "editor", "POST", base+"/export", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"format":"markdown"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "editor", "POST", base+"/export", `{"format":"html","keep_last":1}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var export struct {
		Format   string `json:"format"`
		Markdown string `json:"markdown"`
	}
	if json.Unmarshal(w.Body.Bytes(), &export) != nil || export.Format != "markdown" || !strings.Contains(export.Markdown, "Proof Pack — review rev") {
		t.Fatal(w.Body.String())
	}
	var count int
	if err := f.store.Reader.QueryRow(`SELECT count(*) FROM review_proof_packs`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	w = f.request(t, "editor", "POST", base+"/export", `{"keep_last":0}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := f.store.Reader.QueryRow(`SELECT count(*) FROM review_proof_packs`).Scan(&count); err != nil || count != 2 {
		t.Fatal("zero must disable pruning", count, err)
	}
	if _, err := f.store.Writer.Exec(`UPDATE users SET display_name='Named Reviewer' WHERE id='editor'`); err != nil {
		t.Fatal(err)
	}
	w = f.request(t, "editor", "POST", base+"/export", "")
	var attributed struct {
		ID string `json:"id"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &attributed) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	var actor string
	if err := f.store.Reader.QueryRow(`SELECT created_by FROM review_proof_packs WHERE id=?`, attributed.ID).Scan(&actor); err != nil || actor != "Named Reviewer" {
		t.Fatal("source actor_label", actor, err)
	}

}
