package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/state"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestSourceServiceRealDiscoveryHealthAndLazySweep(t *testing.T) {
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u','u','fixture','fixture',1,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','fixture','/outside','2026-01-01T00:00:00Z')`} {
		if _, err = store.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var starts, lists atomic.Int32
	malformed := atomic.Bool{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		var result any = map[string]any{}
		switch req["method"] {
		case "initialize":
			starts.Add(1)
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			lists.Add(1)
			if malformed.Load() {
				result = map[string]any{"tools": "wrong"}
			} else {
				result = map[string]any{"tools": []any{nil, map[string]any{"name": 4}, map[string]any{"name": "read_items", "title": "Items", "description": "read fixture", "annotations": map[string]any{"readOnlyHint": true}, "inputSchema": map[string]any{"type": "object"}}}}
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer peer.Close()
	registry, tools, approvals := mcprepo.NewRegistry(store), mcprepo.NewTools(store), mcprepo.NewApprovals(store)
	input := mcp.NewServerRow{WorkspaceID: "ws", Name: "configured-off", Transport: "http", URL: &peer.URL, CreatedBy: "u", InjectionRisk: "medium", DefaultToolAccess: "allow"}
	server, err := registry.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	service, err := mcp.NewService(ctx, mcp.ServiceOptions{Registry: registry, Tools: tools, Approvals: approvals})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	// Explicit discovery is allowed for a disabled configured server, source
	// behavior needed by the operator's discovery/configuration workflow.
	discovered, err := service.Discover(ctx, server.ID)
	if err != nil || len(discovered) != 1 || discovered[0].Name != "read_items" || discovered[0].RiskLabel != "read" || discovered[0].Title == nil {
		t.Fatal(discovered, err)
	}
	row, err := registry.Get(ctx, server.ID)
	if err != nil || row.ToolsCount != 1 {
		t.Fatal(row, err)
	}
	row, err = service.HealthCheck(ctx, server.ID)
	if err != nil || row.HealthStatus != "disabled" || starts.Load() != 1 {
		t.Fatal(row, err, starts.Load())
	}
	on := true
	if _, err = registry.Update(ctx, server.ID, mcprepo.ServerPatch{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	row, err = service.HealthCheck(ctx, server.ID)
	if err != nil || row.HealthStatus != "healthy" || row.HealthLatencyMS == nil || starts.Load() != 2 {
		t.Fatal(row, err, starts.Load())
	}
	if _, err = service.Discover(ctx, server.ID); err != nil {
		t.Fatal(err)
	}
	before := starts.Load()
	beforeLists := lists.Load()
	input.Name = "unused"
	input.Enabled = true
	unused, err := registry.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	service.HealthSweep(ctx)
	if starts.Load() != before || lists.Load() != beforeLists+1 {
		t.Fatal("sweep respawned live client or probed unused server", starts.Load(), lists.Load())
	}
	untouched, err := registry.Get(ctx, unused.ID)
	if err != nil || untouched.HealthStatus != "unknown" {
		t.Fatal(untouched, err)
	}
	malformed.Store(true)
	if _, err = service.Discover(ctx, server.ID); err == nil {
		t.Fatal("malformed catalog accepted")
	}
	after, err := tools.ListForServer(ctx, server.ID)
	if err != nil || len(after) != 1 {
		t.Fatal("failed discovery replaced old catalog", after, err)
	}
	service.Close()
	if _, err = service.Discover(ctx, server.ID); err == nil {
		t.Fatal("closed service performed operation")
	}
}
