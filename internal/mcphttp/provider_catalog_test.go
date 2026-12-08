package mcphttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/mcp"
)

func TestMountedDiscoverProjectsOnlyAfterConfigureAdmission(t *testing.T) {
	var providerRequests, lists atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		providerRequests.Add(1)
		var frame struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&frame); err != nil {
			t.Error("invalid local provider request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var result json.RawMessage
		switch frame.Method {
		case "initialize":
			result = json.RawMessage(`{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}`)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			lists.Add(1)
			result = json.RawMessage(`{"tools":[{"name":"read_fixture","description":"Read fixture","inputSchema":null,"annotations":{"readOnlyHint":true}}]}`)
		default:
			t.Error("unexpected provider dispatch")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": frame.ID, "result": result})
	}))
	defer peer.Close()

	var starts int
	available := false
	prepares := 0
	f := newFixtureWithCatalog(t, func(_ context.Context, input []byte) ([]byte, bool) {
		if !available {
			return nil, false
		}
		starts++
		if lists.Load() != 1 || !json.Valid(input) {
			t.Error("projection began before an actual complete provider reply")
		}
		return []byte(`[{"name":"read_fixture","title":null,"description":"Read fixture","input_schema":null,"annotations":{"readOnlyHint":true}}]`), true
	}, func() {
		prepares++
		available = true
	})
	payload, _ := json.Marshal(map[string]any{"name": "fixture", "transport": "http", "url": peer.URL})
	created := f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp/servers", string(payload))
	var server mcp.ServerDetail
	if created.Code != http.StatusOK || json.Unmarshal(created.Body.Bytes(), &server) != nil {
		t.Fatal("fixture managed server creation failed", created.Code)
	}
	path := "/api/v1/mcp/servers/" + server.ID + "/discover"
	repo := access.NewResourceAccessRepo(f.store)
	ctx := context.Background()
	policy, err := repo.GetPolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{
		ID: "fixture-view", SubjectKind: access.SubjectUser, SubjectID: "viewer",
		Effect: access.Allow, Operations: []string{"discover"}, GrantableOperations: []string{},
	})
	if _, err = repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}
	denied := f.request(t, "viewer", "POST", path, "")
	if denied.Code != http.StatusForbidden || starts != 0 || providerRequests.Load() != 0 {
		t.Fatal("denied Discover reached transport or optional projector", denied.Code)
	}
	library := "/api/v1/workspaces/ws/mcp/servers"
	if response := f.request(t, "outsider", "GET", library, ""); response.Code != http.StatusForbidden || prepares != 0 {
		t.Fatal("unauthorized Library request reached the verifier", response.Code)
	}
	if response := f.request(t, "root", "GET", library, ""); response.Code != http.StatusOK || prepares != 1 || starts != 0 || providerRequests.Load() != 0 {
		t.Fatal("authorized Library did not prepare the verifier without dispatch", response.Code)
	}
	read := func() []mcp.Tool {
		t.Helper()
		response := f.request(t, "root", "POST", path, "")
		var tools []mcp.Tool
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &tools) != nil ||
			len(tools) != 1 || tools[0].Name != "read_fixture" || tools[0].InputSchema != nil || tools[0].RiskLabel != "read" {
			t.Fatal("authorized Discover failed to save the one synthetic tool", response.Code)
		}
		return tools
	}
	projected := read()
	available = false
	native := read()
	if starts != 1 || lists.Load() != 2 || projected[0].ID != native[0].ID ||
		!reflect.DeepEqual(projected[0].InputSchema, native[0].InputSchema) ||
		!reflect.DeepEqual(projected[0].Annotations, native[0].Annotations) {
		t.Fatal("worker absence changed the normal catalog or replayed provider traffic")
	}
}
