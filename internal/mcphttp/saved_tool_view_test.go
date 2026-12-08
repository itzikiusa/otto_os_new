package mcphttp

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	sqlite "github.com/mattn/go-sqlite3"

	"otto/internal/access"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
)

func TestMountedSavedMCPViewProjectsOnlyEnabledVisibleMetadata(t *testing.T) {
	ctx := t.Context()
	starts := 0
	available := true
	reply := `[{"name":"fixture_visible","title":"Fixture title","description":"Fixture description","input_schema":{"type":"object"},"annotations":null}]`
	f := newFixtureWithCatalog(t, func(_ context.Context, input []byte) ([]byte, bool) {
		if !available {
			return nil, false
		}
		starts++
		var frame struct {
			Tools []map[string]json.RawMessage `json:"tools"`
		}
		if err := json.Unmarshal(input, &frame); err != nil || len(frame.Tools) != 1 {
			t.Error("projector did not receive exactly one admitted enabled tool")
			return nil, false
		}
		for _, key := range []string{"name", "title", "description", "inputSchema", "annotations"} {
			if _, ok := frame.Tools[0][key]; !ok {
				t.Error("projector omitted supported metadata field", key)
			}
		}
		if len(frame.Tools[0]) != 5 || string(frame.Tools[0]["name"]) != `"fixture_visible"` {
			t.Error("projector received saved authority, configuration, or unauthorized metadata")
		}
		return []byte(reply), true
	}, nil)
	server := createServer(t, f)
	path := "/api/v1/mcp/servers/" + server.ID
	tools := mcprepo.NewTools(f.store)
	title, description := "Fixture title", "Fixture description"
	if err := tools.UpsertDiscovered(ctx, server.ID, []mcp.DiscoveredTool{
		{Name: "fixture_visible", Title: &title, Description: &description, InputSchema: map[string]any{"type": "object"}, RiskLabel: "read", InjectionRisk: "low"},
		{Name: "fixture_disabled", RiskLabel: "read", InjectionRisk: "low"},
		{Name: "fixture_private", RiskLabel: "read", InjectionRisk: "low"},
	}); err != nil {
		t.Fatal(err)
	}
	disabled, err := tools.GetByName(ctx, server.ID, "fixture_disabled")
	if err != nil {
		t.Fatal(err)
	}
	toolToggle := f.request(t, "root", http.MethodPatch, "/api/v1/mcp/tools/"+disabled.ID, `{"enabled":false,"require_approval":true}`)
	if toolToggle.Code != http.StatusOK {
		t.Fatal("fixture tool toggle failed", toolToggle.Code)
	}
	if response := f.request(t, "outsider", http.MethodGet, path, ""); response.Code != http.StatusForbidden || starts != 0 {
		t.Fatal("out-of-scope caller reached the saved catalog", response.Code)
	}
	if response := f.request(t, "root", http.MethodGet, path, ""); response.Code != http.StatusOK || starts != 0 {
		t.Fatal("paused saved server started the worker", response.Code)
	}
	for _, sql := range []string{
		`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('shared','saved-view fixture','/fixture/shared','2026-01-01T00:00:00Z')`,
		`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('shared','outsider','viewer')`,
	} {
		if _, err := f.store.Writer.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	update := f.request(t, "root", http.MethodPatch, path, `{"enabled":true,"shared_workspace_ids":["shared"]}`)
	if update.Code != http.StatusOK {
		t.Fatal("fixture could not enable and share the existing server", update.Code)
	}
	repo := access.NewResourceAccessRepo(f.store)
	policy, err := repo.GetPolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	private := []string{"fixture_private"}
	policy.Rules = append(policy.Rules,
		access.AccessRule{ID: "fixture-view", SubjectKind: access.SubjectUser, SubjectID: "outsider", Effect: access.Allow,
			Operations: []string{"discover", "invoke"}, GrantableOperations: []string{}},
		access.AccessRule{ID: "fixture-private", SubjectKind: access.SubjectUser, SubjectID: "outsider", Effect: access.Deny,
			Operations: []string{"discover"}, Children: &private, GrantableOperations: []string{}},
	)
	if _, err := repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}
	before, err := tools.ListForServer(ctx, server.ID)
	if err != nil || len(before) != 3 || before[2].Name != "fixture_visible" {
		t.Fatal("fixture tool inventory was not saved", err)
	}
	read := func(enabled bool) string {
		t.Helper()
		response := f.request(t, "outsider", http.MethodGet, path, "")
		var view struct {
			Server mcp.ServerDetail `json:"server"`
			Tools  []mcp.Tool       `json:"tools"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &view) != nil ||
			view.Server.ID != server.ID || view.Server.Enabled != enabled || view.Server.Command != "" || view.Server.HasSecret ||
			len(view.Server.SecretEnvKeys) != 0 || view.Server.ToolsCount != 2 ||
			len(view.Tools) != 2 || view.Tools[0].ID != disabled.ID || view.Tools[0].Enabled ||
			!view.Tools[0].RequireApproval || view.Tools[1].Name != "fixture_visible" ||
			view.Tools[1].ID != before[2].ID {
			t.Fatal("ordinary shared view lost saved identity, approval, visibility, or redaction", response.Code)
		}
		return response.Body.String()
	}
	projected := read(true)
	if starts != 1 {
		t.Fatal("authorized saved view did not use the installed projection")
	}
	reply = strings.Replace(reply, "Fixture title", "Invalid replacement", 1)
	if read(true) != projected || starts != 2 {
		t.Fatal("bad worker reply changed the saved public view")
	}
	available = false
	if read(true) != projected || starts != 2 {
		t.Fatal("missing worker changed the saved public view")
	}
	available = true
	update = f.request(t, "root", http.MethodPatch, path, `{"enabled":false}`)
	if update.Code != http.StatusOK {
		t.Fatal("fixture could not pause the same shared server", update.Code)
	}
	read(false)
	if starts != 2 {
		t.Fatal("reopening the paused shared server started the worker")
	}
	after, err := tools.ListForServer(ctx, server.ID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("saved view changed durable tool records")
	}
	var secretRef string
	if err := f.store.Reader.QueryRowContext(ctx, `SELECT secret_ref FROM mcp_servers WHERE id=?`, server.ID).Scan(&secretRef); err != nil || secretRef != "mcp-"+server.ID {
		t.Fatal("saved credential reference changed", err)
	}
	value, exists, err := f.secrets.Get(secretRef)
	if err != nil || !exists || !strings.Contains(value, "synthetic-env") {
		t.Fatal("saved synthetic credential no longer resolves", err)
	}
}

func TestMountedSharedMCPViewKeepsOtherReachableMembership(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	server := createServer(t, f)
	path := "/api/v1/mcp/servers/" + server.ID
	for _, query := range []string{
		`INSERT INTO workspaces(id,name,root_path,created_at) VALUES
			('shared-first','first','/fixture/first','2026-01-01T00:00:00Z'),('shared-second','second','/fixture/second','2026-01-01T00:00:00Z')`,
		`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES
			('shared-first','outsider','viewer'),('shared-second','outsider','editor')`,
	} {
		if _, err := f.store.Writer.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if response := f.request(t, "root", http.MethodPatch, path, `{"shared_workspace_ids":["shared-first","shared-second"]}`); response.Code != http.StatusOK {
		t.Fatal("fixture could not share the saved server", response.Code)
	}
	if err := mcprepo.NewTools(f.store).UpsertDiscovered(ctx, server.ID, []mcp.DiscoveredTool{
		{Name: "fixture_visible", RiskLabel: "read", InjectionRisk: "low"},
		{Name: "fixture_private", RiskLabel: "read", InjectionRisk: "low"},
	}); err != nil {
		t.Fatal(err)
	}
	repo := access.NewResourceAccessRepo(f.store)
	policy, err := repo.GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	visible := []string{"fixture_visible"}
	policy.Rules = append(policy.Rules,
		access.AccessRule{ID: "fixture-discover", SubjectKind: access.SubjectUser, SubjectID: "outsider", Effect: access.Allow, Operations: []string{"discover"}},
		access.AccessRule{ID: "fixture-invoke", SubjectKind: access.SubjectUser, SubjectID: "outsider", Effect: access.Allow, Operations: []string{"invoke"}, Children: &visible},
	)
	if _, err := repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}

	// Remove the first fixture membership after reach selection and before
	// its live authorization. The second membership stays present throughout.
	f.store.Reader.SetMaxOpenConns(1)
	conn, err := f.store.Reader.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var removed bool
	var removeErr error
	err = conn.Raw(func(raw any) error {
		raw.(*sqlite.SQLiteConn).RegisterAuthorizer(func(op int, table, column, _ string) int {
			if !removed && op == sqlite.SQLITE_READ && table == "resource_access_policy_versions" && column == "policy_json" {
				removed = true
				_, removeErr = f.store.Writer.ExecContext(ctx, `DELETE FROM workspace_members WHERE workspace_id='shared-first' AND user_id='outsider'`)
			}
			return sqlite.SQLITE_OK
		})
		return nil
	})
	_ = conn.Close()
	if err != nil {
		t.Fatal(err)
	}

	response := f.request(t, "outsider", http.MethodGet, path, "")
	if !removed || removeErr != nil {
		t.Fatal("fixture did not remove the first selected membership", removeErr)
	}
	var detail struct {
		Server mcp.ServerDetail `json:"server"`
		Tools  []mcp.Tool       `json:"tools"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &detail) != nil ||
		detail.Server.ID != server.ID || detail.Server.Command != "" || detail.Server.HasSecret || detail.Server.ToolsCount != 1 ||
		len(detail.Tools) != 1 || detail.Tools[0].Name != "fixture_visible" || f.handler.options.Service.PooledClients() != 0 {
		t.Fatal("stale membership hid the remaining redacted shared view", response.Code)
	}
}
