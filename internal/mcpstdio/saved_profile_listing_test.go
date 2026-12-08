package mcpstdio

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type savedProfileListingTransport func(*http.Request) (*http.Response, error)

func (f savedProfileListingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestToolsListKeepsBoundSavedProfileAcrossProviderRestoreAndLegacyFallback(t *testing.T) {
	const allowed = "mcp__saved__fixture_read"
	const excluded = "mcp__saved__fixture_hidden"
	const generic = "otto_list_sessions"
	const enabled = `{"enabled":["otto.list_sessions"],"profile":{"ids":["fixture-profile"],"label":"Fixture saved profile","profiles":[{"id":"fixture-profile","name":"Fixture saved profile","all_tools":false,"groups":["sessions","external"],"include_tools":[],"exclude_tools":["mcp__saved__fixture_hidden"]}]}}`
	const gateway = `{"tools":[{"name":"mcp__saved__fixture_read","server_id":"fixture-server","tool":"fixture_read","description":"Allowed fixture schema","inputSchema":{"type":"object"}},{"name":"mcp__saved__fixture_hidden","server_id":"fixture-server","tool":"fixture_hidden","description":"Excluded fixture schema","inputSchema":{"type":"object"}}]}`
	var phase atomic.Int32
	var legacyReads atomic.Int32
	transport := savedProfileListingTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture" ||
			r.Header.Get("X-Otto-Session") != "fixture-session" {
			t.Error("listing left the authenticated read-only path")
		}
		code, body := http.StatusOK, "{}"
		switch r.URL.RequestURI() {
		case "/api/v1/mcp/otto-server/enabled?profiles=fixture-profile":
			switch phase.Load() {
			case 2:
				code = http.StatusNotFound
			case 3:
				body = `{"enabled":["otto.list_sessions"],"profile":{}}`
			default:
				body = enabled
			}
		case "/api/v1/mcp/otto-server/enabled":
			code = http.StatusNotFound
		case "/api/v1/mcp/otto-server":
			legacyReads.Add(1)
			body = `{"tools":[{"name":"otto.list_sessions","enabled":true}]}`
		case "/api/v1/mcp/gateway/tools?workspace_id=fixture-workspace":
			body = gateway
			if phase.Load() == 1 {
				body = `{"tools":[]}`
			}
		default:
			t.Error("listing used an unexpected host route")
			code = http.StatusNotFound
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	newBound := func(profile *string) *toolsContext {
		return newToolsContext(&toolsHTTP{base: "http://127.0.0.1:1", client: &http.Client{Transport: transport}, creds: toolsCredentials{
			token: "fixture", sessionID: ptrString("fixture-session"), workspaceID: ptrString("fixture-workspace"), profiles: profile,
		}}, io.Discard)
	}
	list := func(c *toolsContext) []string {
		t.Helper()
		reply, err := c.handle(t.Context(), toolsValue(t, `{"jsonrpc":"2.0","id":"fixture-list","method":"tools/list"}`), "fixture")
		if err != nil {
			t.Fatal(err)
		}
		rows, ok := serverValue(serverValue(reply, "result"), "tools").([]any)
		if !ok || serverString(reply, "id") != "fixture-list" {
			t.Fatal("missing ordinary JSON-RPC tool list")
		}
		names := make([]string, 0, len(rows))
		for _, row := range rows {
			name := serverString(row, "name")
			names = append(names, name)
			if name == allowed && (serverString(row, "description") != "Allowed fixture schema" ||
				serverString(serverValue(row, "inputSchema"), "type") != "object") {
				t.Fatal("saved tool projection changed")
			}
		}
		return names
	}
	c := newBound(ptrString("fixture-profile"))
	// Use the next cache generation without a wall-clock delay. This fixture is
	// independent of whether explicit tools/list also forces gateway freshness.
	c.now = func() time.Time { return time.Unix(31*int64(phase.Load()), 0) }
	for n, want := range []struct{ allowed, generic bool }{{true, true}, {false, true}, {}, {}, {true, true}} {
		phase.Store(int32(n))
		names := list(c)
		if slices.Contains(names, excluded) || slices.Contains(names, allowed) != want.allowed ||
			slices.Contains(names, generic) != want.generic || (!want.generic && len(names) != 0) {
			t.Fatalf("phase %d advertised a catalog outside the resolved saved profile", n)
		}
	}
	if legacyReads.Load() != 1 {
		t.Fatal("fixture did not reach the old status fallback once")
	}
	names := list(newBound(nil))
	if legacyReads.Load() != 2 || !slices.Contains(names, allowed) || !slices.Contains(names, generic) {
		t.Fatal("unprofiled legacy listing lost its provider or native tools")
	}
}
