package proofhttp

import (
	"encoding/json"
	"otto/internal/proof"
	"strings"
	"testing"
)

func newHTTPPack(t *testing.T, f httpFixture, kind, item string) string {
	t.Helper()
	w := f.request(t, "editor", "POST", "/api/v1/workspaces/ws/proof-packs", `{"work_item_kind":"`+kind+`","work_item_id":"`+item+`"}`)
	var row struct {
		ID string `json:"id"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &row) != nil || row.ID == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	return row.ID
}
func TestActualProofHTTPImmutableSnapshotContentAndMutations(t *testing.T) {
	f := actualHTTPFixture(t)
	id := newHTTPPack(t, f, "manual", "manual")
	base := "/api/v1/proof-packs/" + id
	content := strings.Repeat("é", proof.PreviewCap)
	body, _ := json.Marshal(map[string]any{"kind": "log", "title": "log", "content": content, "status": "info"})
	if w := f.request(t, "editor", "POST", base+"/artifacts", string(body)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var detail DetailResponse
	w := f.request(t, "viewer", "GET", base, "")
	if json.Unmarshal(w.Body.Bytes(), &detail) != nil || len(detail.Artifacts) != 1 || !detail.Artifacts[0].Truncated || len(*detail.Artifacts[0].ContentRef) > proof.PreviewCap {
		t.Fatal(w.Body.String())
	}
	artifact := detail.Artifacts[0].ID
	w = f.request(t, "viewer", "GET", "/api/v1/proof-artifacts/"+artifact+"/content", "")
	var full struct {
		Content string `json:"content"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &full) != nil || full.Content != content {
		t.Fatal(w.Code, len(w.Body.Bytes()))
	}
	w = f.request(t, "editor", "POST", base+"/snapshot", `{"note":"immutable"}`)
	var snapshot struct {
		ID       string          `json:"id"`
		Bundle   json.RawMessage `json:"bundle"`
		ReportMD string          `json:"report_md"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &snapshot) != nil || snapshot.ID == "" || len(snapshot.Bundle) == 0 || snapshot.ReportMD == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.request(t, "editor", "PATCH", base, `{"title":"updated"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"title":"updated"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "viewer", "GET", "/api/v1/proof-snapshots/"+snapshot.ID, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), `"title":"updated"`) {
		t.Fatal("snapshot changed", w.Code, w.Body.String())
	}
	w = f.request(t, "viewer", "GET", base+"/snapshots", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), `"bundle"`) || !strings.Contains(w.Body.String(), snapshot.ID) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "viewer", "GET", base+"/report?format=html", "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/html; charset=utf-8" || !strings.Contains(w.Body.String(), "updated") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.request(t, "editor", "DELETE", "/api/v1/proof-artifacts/"+artifact, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.request(t, "editor", "DELETE", base, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.request(t, "viewer", "GET", base, ""); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestActualProofHTTPWaiverAndOptInArchive(t *testing.T) {
	f := actualHTTPFixture(t)
	id := newHTTPPack(t, f, "session", "s1")
	base := "/api/v1/proof-packs/" + id
	if w := f.request(t, "editor", "POST", base+"/waive", `{"reason":"short"}`); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	t.Setenv("OTTO_PROOF_WAIVER_MIN_ROLE", "admin")
	if w := f.request(t, "editor", "POST", base+"/waive", `{"reason":"source explicit override"}`); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	t.Setenv("OTTO_PROOF_WAIVER_MIN_ROLE", "edit")
	if w := f.request(t, "editor", "POST", base+"/waive", `{"reason":"ééééé","approver":"forged"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"waived_by":"editor"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	stale := newHTTPPack(t, f, "session", "stale")
	if _, err := f.store.Writer.Exec(`UPDATE proof_packs SET updated_at='2000-01-01T00:00:00Z' WHERE id=?`, stale); err != nil {
		t.Fatal(err)
	}
	archive := "/api/v1/workspaces/ws/proof-packs/archive-sessions"
	if w := f.request(t, "editor", "POST", archive, ""); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := f.store.Writer.Exec(`UPDATE workspace_members SET role='admin' WHERE user_id='editor'`); err != nil {
		t.Fatal(err)
	}
	w := f.request(t, "editor", "POST", archive, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"matched":1`) || !strings.Contains(w.Body.String(), `"archived":0`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "editor", "POST", archive, `{"apply":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"archived":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "viewer", "GET", "/api/v1/workspaces/ws/proof-summary?work_items=session:stale", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), stale) {
		t.Fatal(w.Code, w.Body.String())
	}
}
