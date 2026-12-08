package mcphttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/mcprepo"
	"reflect"
	"strings"
	"testing"
)

func TestAutoApproveHTTPSourceScopeAndHumanAuthority(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		return f.send(t, f.tokens["root"], method, path, body, "application/json")
	}
	for _, test := range []struct{ body, contains string }{
		{`{"scope":"global","target_kind":"tool","target":"merge_pr"}`, "second explicit toggle"},
		{`{"scope":"workspace","workspace_id":"ws","target_kind":"tool","target":"aws_sqs_send","allow_irreversible":true}`, "workspace rule would never apply"},
		{`{"scope":"global","workspace_id":"ws","target_kind":"tool","target":"create_pr"}`, "neither workspace_id"},
		{`{"scope":"session","target_kind":"tool","target":"create_pr"}`, "needs session_id"},
		{`{"scope":"workspace","workspace_id":"missing","target_kind":"tool","target":"create_pr"}`, "not_found"},
	} {
		w := call("POST", "/api/v1/mcp/auto-approve", test.body)
		if (w.Code != 400 && w.Code != 404) || !strings.Contains(w.Body.String(), test.contains) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := call("POST", "/api/v1/mcp/auto-approve", `{"scope":"workspace","workspace_id":" ws ","target_kind":"tool","target":" otto.create_pr ","allow_irreversible":true,"note":" note "}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	v := responseObject(t, w)
	id := v["id"].(string)
	if v["name"] != "otto.create_pr — this workspace" || v["enabled"] != true || v["allow_irreversible"] != false || v["workspace_name"] != "fixture" || v["note"] != "note" {
		t.Fatal(v)
	}
	w = call("PATCH", "/api/v1/mcp/auto-approve/"+id, `{"name":" renamed ","note":" untrimmed "}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	v = responseObject(t, w)
	if v["name"] != "renamed" || v["note"] != " untrimmed " {
		t.Fatal(v)
	}
	beforeRow, err := mcprepo.NewAutoApprove(f.store).Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	before := 0
	if err := f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE action='mcp.auto_approve.update'`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	w = call("PATCH", "/api/v1/mcp/auto-approve/"+id, `{"name":"renamed"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	after := 0
	afterRow, err := mcprepo.NewAutoApprove(f.store).Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	expected := before
	if !reflect.DeepEqual(beforeRow, afterRow) {
		expected++
	}
	if err := f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE action='mcp.auto_approve.update'`).Scan(&after); err != nil || after != expected {
		t.Fatal("source row equality audit changed (updated_at participates)", before, after, expected, err)
	}
	if _, err := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('agent','ws','agent','shell','synthetic','idle','/outside','editor','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	managed, _, err := f.authority.IssueSessionAPIToken(ctx, "editor", "agent")
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"POST", "PATCH", "DELETE"} {
		path := "/api/v1/mcp/auto-approve"
		body := `{"scope":"global","target_kind":"tool","target":"broadcast_message"}`
		if method != "POST" {
			path += "/" + id
			body = `{}`
		}
		w = f.send(t, managed, method, path, body, "application/json")
		if w.Code != 403 || !strings.Contains(w.Body.String(), "person signed in") {
			t.Fatal(method, w.Code, w.Body.String())
		}
	}
	// Source MCP Admin may scope a rule to an existing workspace without
	// borrowing a workspace Editor grant; the native effect still authorizes.
	extra := f.send(t, f.tokens["outsider"], "POST", "/api/v1/mcp/auto-approve", `{"scope":"workspace","workspace_id":"ws","target_kind":"tool","target":"comment_pr"}`, "application/json")
	if extra.Code != 201 {
		t.Fatal("source global admin scope was tightened", extra.Code, extra.Body.String())
	}
	extraID := responseObject(t, extra)["id"].(string)
	if cleanup := call("DELETE", "/api/v1/mcp/auto-approve/"+extraID, ""); cleanup.Code != 204 {
		t.Fatal(cleanup.Code, cleanup.Body.String())
	}
	w = call("GET", "/api/v1/mcp/auto-approve", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "categories") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("DELETE", "/api/v1/mcp/auto-approve/"+id, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	rows, err := mcprepo.NewAutoApprove(f.store).List(ctx)
	if err != nil || len(rows) != 0 {
		b, _ := json.Marshal(rows)
		t.Fatal(string(b), err)
	}
}
