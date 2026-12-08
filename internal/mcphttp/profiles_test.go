package mcphttp

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/mcp"
	"strings"
	"testing"
)

func TestSourceProfileHTTPGroupsNormalizationDefaultAndPersonGate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	response := f.request(t, "viewer", "GET", "/api/v1/mcp/profiles", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var listed struct {
		Groups []struct {
			ID       string   `json:"id"`
			Prefixes []string `json:"prefixes"`
			Tools    []string `json:"tools"`
		} `json:"groups"`
		DefaultID string `json:"default_id"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil || len(listed.Groups) != 21 || listed.DefaultID != "full" {
		t.Fatal(listed, err)
	}
	for _, group := range listed.Groups {
		if group.Prefixes == nil || group.Tools == nil {
			t.Fatal("source group arrays became null", group.ID)
		}
	}
	response = f.request(t, "editor", "POST", "/api/v1/mcp/profiles", `{"name":" Mine ","groups":["git","git"],"include_tools":["otto.create_pr","otto_create_pr"]}`)
	if response.Code != 201 {
		t.Fatal(response.Code, response.Body.String())
	}
	var row mcp.ProfileRow
	if err := json.Unmarshal(response.Body.Bytes(), &row); err != nil || row.Name != "Mine" || len(row.Groups) != 1 || len(row.IncludeTools) != 1 || row.IncludeTools[0] != "create_pr" {
		t.Fatal(row, err)
	}
	response = f.request(t, "editor", "POST", "/api/v1/mcp/profiles/"+row.ID+"/default", `{}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = f.request(t, "editor", "PATCH", "/api/v1/mcp/profiles/full", `{"name":"changed"}`)
	if response.Code != 400 {
		t.Fatal(response.Code, response.Body.String())
	}
	ctx := context.Background()
	if _, err := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('agent','ws','agent','shell','Fixture','running','/outside','root','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	token, _, err := auth.New(f.store).IssueSessionAPIToken(ctx, "root", "agent")
	if err != nil {
		t.Fatal(err)
	}
	f.tokens["agent"] = token
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/api/v1/mcp/profiles", `{"name":"Agent","groups":["git"]}`},
		{"PATCH", "/api/v1/mcp/profiles/" + row.ID, `{"name":"Agent edit"}`},
		{"DELETE", "/api/v1/mcp/profiles/" + row.ID, ""},
		{"POST", "/api/v1/mcp/profiles/" + row.ID + "/default", ""},
	} {
		response = f.request(t, "agent", tc.method, tc.path, tc.body)
		if response.Code != 403 || !strings.Contains(response.Body.String(), "person signed in") {
			t.Fatal("managed root did not receive the profile person refusal", tc.method, response.Code, response.Body.String())
		}
	}
	response = f.request(t, "agent", "POST", "/api/v1/mcp/profiles", "{")
	if response.Code != 400 {
		t.Fatal("profile JSON extraction lost precedence", response.Code, response.Body.String())
	}
	response = f.request(t, "editor", "DELETE", "/api/v1/mcp/profiles/"+row.ID, "")
	if response.Code != 204 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = f.request(t, "viewer", "GET", "/api/v1/mcp/profiles", "")
	if err = json.Unmarshal(response.Body.Bytes(), &listed); err != nil || listed.DefaultID != "full" {
		t.Fatal(listed, err)
	}
	var count int
	if err = f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE action LIKE 'mcp.profile.%'`).Scan(&count); err != nil || count != 3 {
		t.Fatal("profile admin audit missing", count, err)
	}
}
