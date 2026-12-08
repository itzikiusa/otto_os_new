//go:build !otto_mcp_provider_disabled

package mcphttp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"otto/internal/mcp"
)

func TestMountedSavedMCPHealthKeepsReconnectedSession(t *testing.T) {
	var starts, requests atomic.Int32
	var listSession atomic.Value
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var frame struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&frame); err != nil {
			t.Error("invalid fixture request", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var result json.RawMessage
		switch frame.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", fmt.Sprintf("fixture-%d", starts.Add(1)))
			result = json.RawMessage(`{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}`)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			listSession.Store(r.Header.Get("Mcp-Session-Id"))
			result = json.RawMessage(`{"tools":[{"name":"read_fixture","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}`)
		default:
			t.Error("unexpected fixture method", frame.Method)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": frame.ID, "result": result})
	}))
	t.Cleanup(peer.Close)

	f := newFixture(t)
	library := "/api/v1/workspaces/ws/mcp/servers"
	request := func(method, url, body string, target any) {
		t.Helper()
		response := f.request(t, "root", method, url, body)
		if response.Code != http.StatusOK {
			t.Fatalf("%s %s returned %d: %s", method, url, response.Code, response.Body)
		}
		if err := json.Unmarshal(response.Body.Bytes(), target); err != nil {
			t.Fatal("invalid fixture response", err)
		}
	}
	var server mcp.ServerDetail
	request(http.MethodPost, library, fmt.Sprintf(`{"name":"fixture","transport":"http","url":%q,"enabled":true}`, peer.URL), &server)
	path := "/api/v1/mcp/servers/" + server.ID
	var tools []mcp.Tool
	request(http.MethodPost, path+"/discover", "", &tools)
	if len(tools) != 1 || starts.Load() != 1 {
		t.Fatal("initial Discover failed to establish one session and tool")
	}
	toolID := tools[0].ID
	before := requests.Load()
	reopen := func(enabled bool) {
		t.Helper()
		var rows []mcp.ServerDetail
		request(http.MethodGet, library, "", &rows)
		var view struct {
			Server mcp.ServerDetail `json:"server"`
			Tools  []mcp.Tool       `json:"tools"`
		}
		request(http.MethodGet, path, "", &view)
		if len(rows) != 1 || rows[0].ID != server.ID || rows[0].Enabled != enabled || rows[0].ToolsCount != 1 ||
			view.Server.ID != server.ID || view.Server.Enabled != enabled || len(view.Tools) != 1 || view.Tools[0].ID != toolID {
			t.Fatal("reopening the saved server changed its identity, state or tool")
		}
	}
	request(http.MethodPatch, path, `{"enabled":false}`, &server)
	request(http.MethodPost, path+"/health", "", &server)
	if server.Enabled || server.HealthStatus != "disabled" || server.HealthLatencyMS != nil {
		t.Fatal("paused server did not report disabled health")
	}
	reopen(false)
	request(http.MethodPatch, path, `{"enabled":true}`, &server)
	reopen(true)
	if requests.Load() != before {
		t.Fatal("toggling, reopening or checking the paused server contacted the fixture")
	}

	request(http.MethodPost, path+"/health", "", &server)
	if !server.Enabled || server.HealthStatus != "healthy" || server.HealthCheckedAt == nil || server.HealthLatencyMS == nil || starts.Load() != 2 {
		t.Fatal("Health did not establish one fresh session for the enabled server")
	}
	request(http.MethodPost, path+"/discover", "", &tools)
	if got, _ := listSession.Load().(string); got != "fixture-2" {
		t.Fatalf("tools/list session = %q, want the session established by Health (%q)", got, "fixture-2")
	}
	if starts.Load() != 2 || len(tools) != 1 || tools[0].ID != toolID {
		t.Fatal("Discover did not reuse the session verified by Health", starts.Load())
	}
}
