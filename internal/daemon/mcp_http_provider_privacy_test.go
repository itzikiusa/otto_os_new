package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/mcp"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMCPMountedProviderFailuresKeepSavedHeaderPrivate(t *testing.T) {
	const header = "X-Synthetic-Privacy"
	const private = "inert-mcp-provider-header-echo"
	const tool = "read_fixture"
	const initializeError = "initialize: MCP HTTP JSON-RPC error (code -32602)"
	const invokeError = "MCP HTTP JSON-RPC error (code -32001)"
	var mode, initializations, deliveries atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get(header) != private {
			t.Error("the synthetic provider received the wrong saved header or method")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var request struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("invalid synthetic provider envelope")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		echo := func(code int) {
			reply["error"] = map[string]any{"code": code, "message": private, "data": map[string]any{"fixture": private}}
		}
		switch request.Method {
		case "initialize":
			initializations.Add(1)
			switch mode.Load() {
			case 0:
				echo(-32602)
			case 1:
				reply["result"] = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{},
					"serverInfo": map[string]string{"name": "inert-test-peer", "version": "1"}}
			default:
				w.WriteHeader(http.StatusBadGateway)
				_, _ = fmt.Fprint(w, private)
				return
			}
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			reply["result"] = map[string]any{"tools": []any{map[string]any{"name": tool,
				"inputSchema": map[string]any{"type": "object"}, "annotations": map[string]any{"readOnlyHint": true}}}}
		case "tools/call":
			deliveries.Add(1)
			echo(-32001)
		default:
			t.Error("unexpected provider method")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if json.NewEncoder(w).Encode(reply) != nil {
			t.Error("could not write synthetic provider response")
		}
	}))
	t.Cleanup(peer.Close)
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, options *BootOptions) { options.Secrets = vault })
	owner, token := seedAccount(t, f, "mcp-privacy-fixture-owner", true)
	ctx := context.Background()
	workspace, err := workspaces.New(f.store).Create(ctx, "MCP privacy fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) []byte {
		t.Helper()
		reply := call(t, f.app.handler, method, "/api/v1"+path, body, token, nil)
		if strings.Contains(reply.Body.String(), private) || strings.Contains(reply.Body.String(), "secret_ref") {
			t.Fatal("public MCP reply contained synthetic credential material")
		}
		if reply.Code != http.StatusOK {
			t.Fatalf("ordinary route returned HTTP %d", reply.Code)
		}
		return reply.Body.Bytes()
	}
	body, err := json.Marshal(map[string]any{"name": "Inert registered peer", "transport": "http", "url": peer.URL,
		"enabled": true, "default_tool_access": "allow", "injection_risk": "low",
		"secret_headers": map[string]string{header: private}})
	if err != nil {
		t.Fatal(err)
	}
	var saved mcp.ServerDetail
	if err = json.Unmarshal(request(http.MethodPost, "/workspaces/"+workspace.ID+"/mcp/servers", string(body)), &saved); err != nil ||
		saved.ID == "" || !saved.HasSecret {
		t.Fatal("ordinary CP2 did not save the synthetic reference")
	}
	route := "/mcp/servers/" + saved.ID
	checkHealth := func(want string) {
		t.Helper()
		var row mcp.ServerDetail
		if err := json.Unmarshal(request(http.MethodPost, route+"/health", "{}"), &row); err != nil ||
			row.ID != saved.ID || row.HealthStatus != "unhealthy" || row.HealthError == nil || *row.HealthError != want {
			t.Fatal("ordinary CP6 did not preserve saved identity and masked health failure")
		}
	}
	checkHealth(initializeError)
	if initializations.Load() != 1 {
		t.Fatal("rejected initialization was repeated")
	}
	mode.Store(1)
	var discovered []mcp.Tool
	if err := json.Unmarshal(request(http.MethodPost, route+"/discover", "{}"), &discovered); err != nil ||
		len(discovered) != 1 || discovered[0].Name != tool {
		t.Fatal("normal provider discovery did not recover")
	}
	var result struct {
		Decision string            `json:"decision"`
		Executed bool              `json:"executed"`
		IsError  bool              `json:"is_error"`
		Content  map[string]string `json:"content"`
	}
	if err := json.Unmarshal(request(http.MethodPost, route+"/tools/"+tool+"/invoke", `{"arguments":{}}`), &result); err != nil ||
		result.Decision != "allowed" || !result.Executed || !result.IsError || result.Content["error"] != invokeError ||
		deliveries.Load() != 1 || initializations.Load() != 2 {
		t.Fatal("CP9 did not return a masked terminal error after one permitted call")
	}
	var audit []mcp.CallLogRow
	if err := json.Unmarshal(request(http.MethodGet, "/mcp/audit?server_id="+saved.ID+"&tool="+tool, ""), &audit); err != nil ||
		len(audit) != 1 || audit[0].OK || audit[0].Decision != "allowed" || audit[0].Error == nil ||
		*audit[0].Error != invokeError || audit[0].CallerUserID == nil || *audit[0].CallerUserID != owner.ID {
		t.Fatal("ordinary Activity did not retain the masked invocation failure")
	}
	mode.Store(2)
	checkHealth("http 502 Bad Gateway")
	credential, found, err := vault.Get("mcp-" + saved.ID)
	if err != nil || !found || !strings.Contains(credential, private) || deliveries.Load() != 1 || initializations.Load() != 3 {
		t.Fatal("privacy handling changed saved credential custody or sent extra work")
	}
}
