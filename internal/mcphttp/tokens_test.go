package mcphttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/auth"
	"strings"
	"testing"
)

func TestMCPTokenHTTPSourceOwnerScopeRotationAndImmediateCacheEviction(t *testing.T) {
	t.Parallel()
	f := newOutwardFixtureNoNetwork(t)
	ctx := context.Background()
	call := func(who, method, path, body string) *httptest.ResponseRecorder {
		return f.send(t, f.tokens[who], method, path, body, "application/json")
	}
	for _, who := range []string{"viewer"} {
		for _, method := range []string{"GET", "POST"} {
			w := call(who, method, "/api/v1/mcp/tokens", `{}`)
			if w.Code != 403 {
				t.Fatal(who, method, w.Code, w.Body.String())
			}
		}
	}
	w := call("editor", "POST", "/api/v1/mcp/tokens", `{"user_id":"root"}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "only root may mint") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("editor", "POST", "/api/v1/mcp/tokens", `{"label":" fixture ","scope":{"tools":["otto.create_pr","list_repos"],"allow_writes":false,"workspace_id":""}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	object := responseObject(t, w)
	old := object["token"].(string)
	info := object["info"].(map[string]any)
	id := info["id"].(string)
	credential, err := f.authority.Authenticate(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	if credential.EffectiveUser.ID != "editor" || credential.MCPScope == nil || credential.MCPScope.AllowWrites || credential.MCPScope.WorkspaceID != nil || strings.Join(*credential.MCPScope.Tools, ",") != "create_pr,list_repos" {
		t.Fatal("source scope normalization changed", credential)
	}
	w = call("root", "POST", "/api/v1/mcp/tokens", `{"label":"other"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	other := responseObject(t, w)["token"].(string)
	if _, err = f.authority.Authenticate(ctx, other); err != nil {
		t.Fatal(err)
	}
	// Actual cache is populated above before rotating/revoking through HTTP.
	w = call("editor", "POST", "/api/v1/mcp/tokens/"+id+"/rotate", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	rotated := responseObject(t, w)
	fresh := rotated["token"].(string)
	freshInfo := rotated["info"].(map[string]any)
	if rotated["revoked_id"] != id || freshInfo["user_id"] != "editor" || freshInfo["label"] != " fixture " {
		t.Fatal(rotated)
	}
	if _, err = f.authority.Authenticate(ctx, old); err == nil {
		t.Fatal("old token still cached after rotate")
	}
	if _, err = f.authority.Authenticate(ctx, other); err != nil {
		t.Fatal("rotation revoked unrelated token", err)
	}
	if _, err = f.authority.Authenticate(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	freshID := freshInfo["id"].(string)
	w = call("outsider", "POST", "/api/v1/mcp/tokens/"+freshID+"/rotate", "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "another user") {
		t.Fatal(w.Code, w.Body.String())
	}
	// MCP Admin may revoke other owner; cannot rotate it to acquire credentials.
	w = call("outsider", "DELETE", "/api/v1/mcp/tokens/"+freshID, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err = f.authority.Authenticate(ctx, fresh); err == nil {
		t.Fatal("revoked token survived actual shared cache")
	}
	w = call("root", "DELETE", "/api/v1/mcp/tokens/"+freshID, "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("editor", "GET", "/api/v1/mcp/tokens", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), other) || strings.Contains(w.Body.String(), old) || strings.Contains(w.Body.String(), fresh) {
		t.Fatal("list leaked token", w.Code)
	}
	var logs []string
	rows, err := f.store.Reader.Query(`SELECT coalesce(detail,'') FROM audit_log WHERE action LIKE 'mcp.token.%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		logs = append(logs, raw)
	}
	b, _ := json.Marshal(logs)
	if strings.Contains(string(b), old) || strings.Contains(string(b), fresh) {
		t.Fatal("audit leaked token")
	}
}
func TestMCPTokenHTTPSourceScopeDefaultsAndTypedFailures(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	for _, test := range []struct {
		raw    string
		status int
		writes bool
		empty  bool
	}{
		{`{}`, 200, true, false}, {`{"scope":null}`, 200, true, false}, {`{"scope":{}}`, 200, false, false},
		{`{"scope":[[]]}`, 200, false, true}, {`{"scope":{"tools":[]}}`, 200, false, true},
		{`{"scope":{"allow_writes":null}}`, 422, false, false}, {`{"scope":{"allow_writes":true,"allow_writes":false}}`, 422, false, false}, {`{"scope":{"tools":[" unknown "]}}`, 400, false, false}, {`{"scope":3}`, 422, false, false},
	} {
		w := f.send(t, f.tokens["root"], "POST", "/api/v1/mcp/tokens", test.raw, "application/json")
		if w.Code != test.status {
			t.Fatal(test.raw, w.Code, w.Body.String())
		}
		if w.Code == 200 {
			o := responseObject(t, w)
			a, err := f.authority.Authenticate(context.Background(), o["token"].(string))
			if err != nil || a.MCPScope == nil || a.MCPScope.AllowWrites != test.writes {
				t.Fatal(test.raw, a, err)
			}
			if test.empty && (a.MCPScope.Tools == nil || len(*a.MCPScope.Tools) != 0) {
				t.Fatal("empty tools widened")
			}
		}
	}
	token, _, err := f.authority.IssueMCPTokenWithScope(context.Background(), "root", nil, auth.UnrestrictedMCPScope())
	if err != nil {
		t.Fatal(err)
	}
	w := f.send(t, token, "GET", "/api/v1/mcp/tokens", "", "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
