package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/settings"
	"otto/internal/workspaces"
)

func TestMCPManagedDirectHTTPRetainsNativeTargetPermissions(t *testing.T) {
	f := newComposedMCPFixture(t)
	ctx := context.Background()
	user, _ := seedAccount(t, f.boot, "managed-api-no-mcp-config", false)
	own, err := workspaces.New(f.boot.store).Create(ctx, "Managed own", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.boot.store.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,'api_client','edit')`, user.ID); err != nil {
		t.Fatal(err)
	}
	const session = "managed-target-negative"
	if _, err := f.boot.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES(?,?,'agent','shell','Negative','idle','/outside',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, session, own.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	managed, _, err := f.authority.IssueSessionAPIToken(ctx, user.ID, session)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"mcp_otto_server_enabled": "true", "mcp_otto_server_tools": `["api_upsert_request"]`, "mcp_require_approval_dangerous": "false"} {
		if err := settings.New(f.boot.store).Put(ctx, key, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(workspace string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"tool": "otto.api_upsert_request", "arguments": map[string]any{"workspace_id": workspace, "name": "Unauthorized native target", "method": "GET", "url": "https://example.invalid/never-executed"}})
		response := call(t, f.handler, "POST", "/api/v1/mcp/otto-tools/invoke", string(body), managed, nil)
		status(t, response, 200)
		return response.Body.String()
	}
	noWrite := func() {
		t.Helper()
		var count int
		if err := f.boot.store.Reader.QueryRow(`SELECT count(*) FROM api_requests WHERE name='Unauthorized native target'`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("unauthorized target write count=%d", count)
		}
	}
	wrongWorkspace := invoke(f.workspace)
	noWrite()
	if !strings.Contains(wrongWorkspace, `"is_error":true`) && !strings.Contains(wrongWorkspace, `"decision":"denied"`) {
		t.Fatalf("foreign workspace target not denied: %s", wrongWorkspace)
	}
	if _, err := f.boot.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, session); err != nil {
		t.Fatal(err)
	}
	readOnly := invoke(own.ID)
	noWrite()
	if !strings.Contains(readOnly, `"decision":"denied"`) || !strings.Contains(readOnly, "read-only") {
		t.Fatalf("managed read-only reached mutation: %s", readOnly)
	}
	if _, err := f.boot.store.Writer.Exec(`UPDATE sessions SET meta_json='{}' WHERE id=?`, session); err != nil {
		t.Fatal(err)
	}
	if err := f.boot.app.grants.SetGrants(ctx, user.ID, nil); err != nil {
		t.Fatal(err)
	}
	noFeature := invoke(own.ID)
	noWrite()
	if !strings.Contains(noFeature, `"is_error":true`) && !strings.Contains(noFeature, `"decision":"denied"`) {
		t.Fatalf("native target feature grant bypassed: %s", noFeature)
	}
}
