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

func TestMountedMCPRejectedMetadataEditKeepsLiveSession(t *testing.T) {
	var starts atomic.Int32
	var latestListSession atomic.Value
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var frame struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.NewDecoder(r.Body).Decode(&frame) != nil {
			w.WriteHeader(http.StatusBadRequest)
			t.Error("invalid inert provider frame")
			return
		}
		var result string
		switch frame.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", fmt.Sprintf("fixture-%d", starts.Add(1)))
			result = `{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}`
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			latestListSession.Store(r.Header.Get("Mcp-Session-Id"))
			result = `{"tools":[{"name":"fixture_read","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}`
		default:
			w.WriteHeader(http.StatusBadRequest)
			t.Error("unexpected inert provider operation")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": frame.ID, "result": json.RawMessage(result)})
	}))
	t.Cleanup(peer.Close)
	f := newFixture(t)
	const library = "/api/v1/workspaces/ws/mcp/servers"
	create := func(name string, enabled bool) mcp.ServerDetail {
		t.Helper()
		body := fmt.Sprintf(`{"name":%q,"transport":"http","url":%q,"enabled":%t}`, name, peer.URL, enabled)
		response := f.request(t, "root", http.MethodPost, library, body)
		var row mcp.ServerDetail
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &row) != nil || row.ID == "" {
			t.Fatalf("ordinary saved server setup status=%d", response.Code)
		}
		return row
	}
	first := create("fixture-active", true)
	_ = create("fixture-occupied", false)
	path := "/api/v1/mcp/servers/" + first.ID
	discover := func(wantSession string, wantStarts int32) string {
		t.Helper()
		response := f.request(t, "root", http.MethodPost, path+"/discover", "{}")
		var rows []mcp.Tool
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &rows) != nil ||
			len(rows) != 1 || rows[0].ServerID != first.ID || latestListSession.Load() != wantSession || starts.Load() != wantStarts {
			t.Fatalf("ordinary Discover used an unexpected saved session or tool, status=%d, starts=%d", response.Code, starts.Load())
		}
		return rows[0].ID
	}
	tool := discover("fixture-1", 1)
	if response := f.request(t, "root", http.MethodPatch, path, `{"name":"fixture-occupied"}`); response.Code != http.StatusConflict {
		t.Fatalf("did not reach expected duplicate-name fault, status=%d", response.Code)
	}
	if discover("fixture-1", 1) != tool {
		t.Fatal("rejected edit changed the saved tool ID")
	}
	if response := f.request(t, "root", http.MethodPatch, path, `{"description":"committed fixture change"}`); response.Code != http.StatusOK {
		t.Fatalf("ordinary committed edit status=%d", response.Code)
	}
	if discover("fixture-2", 2) != tool {
		t.Fatal("committed edit changed the saved tool ID")
	}
}
