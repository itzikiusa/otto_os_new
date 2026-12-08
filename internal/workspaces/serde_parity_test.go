package workspaces

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkspaceRichTimestampAndSerdeParity(t *testing.T) {
	var w Workspace
	e := json.Unmarshal([]byte(`["w","n","/fixture",{},false,"2016-12-31T23:59:60.120Z"]`), &w)
	if e != nil {
		t.Fatal("source positional workspace/leap rejected", e)
	}
	wire, e := json.Marshal(w)
	if e != nil || !strings.Contains(string(wire), `"created_at":"2016-12-31T23:59:60.120Z"`) {
		t.Fatal(string(wire), e)
	}
	for _, bad := range []string{`{}`, `{"id":"a","name":"n","name":"m","root_path":"/f","settings":{},"archived":false,"created_at":"2026-01-01T00:00:00Z"}`, `{"ID":"a","name":"n","root_path":"/f","settings":{},"archived":false,"created_at":"2026-01-01T00:00:00Z"}`, `{"id":"a","name":"\ud800","root_path":"/f","settings":{},"archived":false,"created_at":"2026-01-01T00:00:00Z"}`} {
		if e = json.Unmarshal([]byte(bad), &w); e == nil {
			t.Fatal("source-invalid workspace accepted", bad)
		}
	}
	var role Role
	if e = json.Unmarshal([]byte(`{"editor":null}`), &role); e != nil || role != Editor {
		t.Fatal(role, e)
	}
	var m Member
	if e = json.Unmarshal([]byte(`["u","user","display",{"admin":null}]`), &m); e != nil || m.Role != Admin {
		t.Fatal(m, e)
	}
	var sm SetMemberEntry
	if e = json.Unmarshal([]byte(`["u","viewer"]`), &sm); e != nil || sm.Role != Viewer {
		t.Fatal(sm, e)
	}
	var req UpdateWorkspaceContextReq
	if e = json.Unmarshal([]byte(`[null,"soul",null,true]`), &req); e != nil || !req.Skills.Present || req.Skills.Value != nil || req.Soul.Value == nil || *req.Soul.Value != "soul" || req.IncludeMemory == nil || !*req.IncludeMemory {
		t.Fatal(req, e)
	}
	if e = json.Unmarshal([]byte(`{"soul":"a","soul":"b"}`), &req); e == nil {
		t.Fatal("duplicate context field accepted")
	}
}
func TestWorkspaceSQLLeapTimestampRoundTrip(t *testing.T) {
	repo, store, user := fixture(t)
	w, e := repo.Create(context.Background(), "fixture", "/fixture", user.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.Writer.Exec(`UPDATE workspaces SET created_at='2016-12-31T23:59:60.123400+00:00' WHERE id=?`, w.ID); e != nil {
		t.Fatal(e)
	}
	w, e = repo.Get(context.Background(), w.ID)
	if e != nil {
		t.Fatal("source SQL leap rejected", e)
	}
	wire, e := json.Marshal(w)
	if e != nil || !strings.Contains(string(wire), `"created_at":"2016-12-31T23:59:60.123400Z"`) {
		t.Fatal(string(wire), e)
	}
}
func TestContextTypedEmptyVectorsSerializeAsArrays(t *testing.T) {
	var values []string
	req := UpdateWorkspaceContextReq{Skills: Nullable[[]string]{Present: true, Value: &values}, References: &values, Artifacts: &values}
	raw, e := json.Marshal(req)
	if e != nil {
		t.Fatal(e)
	}
	var fields map[string]json.RawMessage
	if e = json.Unmarshal(raw, &fields); e != nil {
		t.Fatal(e)
	}
	for _, key := range []string{"skills", "references", "artifacts"} {
		if string(fields[key]) != "[]" {
			t.Fatalf("source Vec for %s serialized as %s", key, fields[key])
		}
	}
}
func TestWorkspaceJSONColumnUsesSerdeValueRules(t *testing.T) {
	r, s, u := fixture(t)
	v, e := r.Create(context.Background(), "fixture", "/fixture", u.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{`{"bad":"\ud800"}`, `{"big":1e999}`} {
		if _, e = s.Writer.Exec(`UPDATE workspaces SET settings_json=? WHERE id=?`, raw, v.ID); e != nil {
			t.Fatal(e)
		}
		if _, e = r.Get(context.Background(), v.ID); e == nil {
			t.Fatal("source-invalid settings row accepted", raw)
		}
	}
}
func TestWorkspaceFlattenedRoleRetainsMapAndContentRules(t *testing.T) {
	var w WorkspaceWithRole
	raw := `{"id":"w","name":"n","root_path":"/f","settings":{},"archived":false,"created_at":"2026-1-1 0:0:0Z","my_role":{"editor":null}}`
	if e := json.Unmarshal([]byte(raw), &w); e != nil || w.ID != "w" || w.MyRole != Editor {
		t.Fatal(w, e)
	}
	wire, e := json.Marshal(w)
	if e != nil || !strings.Contains(string(wire), `"my_role":"editor"`) || strings.Contains(string(wire), `"workspace"`) {
		t.Fatal(string(wire), e)
	}
	for _, bad := range []string{`["w","n","/f",{},false,"2026-01-01T00:00:00Z","editor"]`, strings.TrimSuffix(raw, "}") + `,"unknown":"\ud800"}`, strings.TrimSuffix(raw, "}") + `,"unknown":1e999}`} {
		if e = json.Unmarshal([]byte(bad), &w); e == nil {
			t.Fatal("flattened Content/mapping rules lost", bad)
		}
	}
	var plain Workspace
	known := `{"id":"w","name":"n","root_path":"/f","settings":{},"archived":false,"created_at":"2026-01-01T00:00:00Z","unknown":{"bad":"\ud800","big":1e999}}`
	if e = json.Unmarshal([]byte(known), &plain); e != nil {
		t.Fatal("plain struct unknown IgnoredAny changed", e)
	}
}
