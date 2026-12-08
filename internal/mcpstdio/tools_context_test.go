package mcpstdio

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestToolsContextSourceEnableCacheFailureAnd404Fallback(t *testing.T) {
	var enabled, status atomic.Int32
	var mode atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/mcp/otto-server" {
			status.Add(1)
			io.WriteString(w, `{"tools":[{"name":"otto.create_pr","enabled":true},{"name":"otto.delete_repo","enabled":false}]}`)
			return
		}
		enabled.Add(1)
		switch mode.Load() {
		case 0:
			io.WriteString(w, `{"enabled":["otto.create_pr",7],"ui_granted":true}`)
		case 1:
			w.WriteHeader(503)
			io.WriteString(w, `{"message":"temporary"}`)
		case 2:
			w.WriteHeader(404)
			io.WriteString(w, `{}`)
		}
	}))
	defer peer.Close()
	c := newToolsContext(privateToolsHTTP(t, peer), io.Discard)
	now := time.Now()
	c.now = func() time.Time { return now }
	info := c.enabledInfo(context.Background(), false)
	if info == nil || len(info.names) != 1 || !info.uiGranted {
		t.Fatal("enabled projection changed")
	}
	mode.Store(1)
	if c.enabledInfo(context.Background(), true) != nil {
		t.Fatal("failed fresh fetch fabricated info")
	}
	if c.enabledInfo(context.Background(), false) == nil || enabled.Load() != 2 || status.Load() != 0 {
		t.Fatal("fresh failure erased valid old cache or caused fallback")
	}
	now = now.Add(5 * time.Second)
	mode.Store(2)
	info = c.enabledInfo(context.Background(), false)
	if info == nil || info.uiGranted || len(info.names) != 1 || status.Load() != 1 {
		t.Fatal("source404 fallback changed")
	}
}
func TestToolsContextSourceGatewayCacheAndFreshMissInvocation(t *testing.T) {
	var lists, invokes atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			n := lists.Add(1)
			if r.URL.RequestURI() != "/api/v1/mcp/gateway/tools?workspace_id=ws" {
				t.Error(r.URL)
			}
			if n == 1 {
				io.WriteString(w, `{"tools":[]}`)
			} else {
				io.WriteString(w, `{"tools":[{"name":"mcp__server__tool","server_id":"s","tool":"actual","description":"desc","inputSchema":{"type":"object"}}]}`)
			}
			return
		}
		invokes.Add(1)
		raw, _ := io.ReadAll(r.Body)
		want := `{"server_id":"s","tool":"actual","arguments":{"x":1},"workspace_id":"ws","session_id":"native-session"}`
		if string(raw) != want || r.URL.Path != "/api/v1/mcp/gateway/invoke" {
			t.Errorf("gateway source call %s %s", r.URL, raw)
		}
		io.WriteString(w, `{"decision":"pending_approval"}`)
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	c := newToolsContext(h, io.Discard)
	if len(c.gatewayTools(context.Background(), false)) != 0 || len(c.gatewayTools(context.Background(), false)) != 0 || lists.Load() != 1 {
		t.Fatal("empty gateway list not cached")
	}
	v, isErr, err := c.gatewayCall(context.Background(), "mcp__server__tool", toolsValue(t, `{"x":1}`))
	if err != nil || isErr || serverString(v, "decision") != "pending_approval" || lists.Load() != 2 || invokes.Load() != 1 {
		t.Fatal("fresh cache miss call failed")
	}
}
func TestToolsContextSourceGrantSyncAndGovernedArguments(t *testing.T) {
	var enabled atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/mcp/gateway/tools" {
			io.WriteString(w, `{"tools":[]}`)
			return
		}
		if r.Method == "GET" {
			enabled.Add(1)
			io.WriteString(w, `{"enabled":["otto.ui_state","otto.create_pr"],"ui_granted":false}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		if string(raw) != `{"tool":"otto.ui_state","arguments":{"z":1},"wait_seconds":15}` {
			t.Errorf("optional workspace was injected %s", raw)
		}
		io.WriteString(w, `{"decision":"allowed","executed":true,"ui_granted":true,"content":{}}`)
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	c := newToolsContext(h, io.Discard)
	var notices atomic.Int32
	c.setNotify(func(value any) bool {
		if serverString(value, "method") != "notifications/tools/list_changed" {
			t.Error("wrong notification")
		}
		notices.Add(1)
		return true
	})
	listing, err := c.listTools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	foundStub := false
	for _, tool := range listing {
		foundStub = foundStub || serverString(tool, "name") == toolsUIRequestControl
	}
	if !foundStub {
		t.Fatal("ungranted UI listing missing stub")
	}
	for range 2 {
		_, _, err = c.governedCall(context.Background(), "otto_ui_state", toolsValue(t, `{"z":1}`))
		if err != nil {
			t.Fatal(err)
		}
	}
	if enabled.Load() != 1 || notices.Load() != 1 {
		t.Fatal("grant response triggered refetch or duplicate notification")
	}
	listing, err = c.listTools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listing {
		if serverString(tool, "name") == toolsUIRequestControl {
			t.Fatal("cached grant stale after actual UI reply")
		}
	}
	c.setNotify(nil)
	c.syncUIGrant(false)
	if notices.Load() != 1 {
		t.Fatal("notification sent after shutdown")
	}
}
func TestToolsContextSourceProfileParsedWithoutRequestedIDs(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/mcp/gateway/tools" {
			io.WriteString(w, `{"tools":[]}`)
			return
		}
		io.WriteString(w, `{"enabled":["otto.get_pr","otto.list_pr_reviews"],"profile":{"ids":["p"],"label":"Only","profiles":[{"id":"p","name":"Only","include_tools":["otto_get_pr"]}]}}`)
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	c := newToolsContext(h, io.Discard)
	list, err := c.listTools(context.Background())
	if err != nil || len(list) != 1 || serverString(list[0], "name") != "otto_get_pr" {
		t.Fatalf("source supplied filter not applied %v", err)
	}

}

func TestToolsContextSourceCancelledCacheWaiterDoesNotFetch(t *testing.T) {
	started := make(chan struct{})
	var requests atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); close(started); <-r.Context().Done() }))
	defer peer.Close()
	c := newToolsContext(privateToolsHTTP(t, peer), io.Discard)
	firstCtx, stopFirst := context.WithCancel(context.Background())
	defer stopFirst()
	firstDone := make(chan struct{})
	go func() { defer close(firstDone); c.enabledInfo(firstCtx, false) }()
	<-started
	waiterCtx, stopWaiter := context.WithCancel(context.Background())
	stopWaiter()
	waiterDone := make(chan struct{})
	go func() {
		defer close(waiterDone)
		if c.enabledInfo(waiterCtx, true) != nil {
			t.Error("cancelled waiter received info")
		}
	}()
	select {
	case <-waiterDone:
	case <-time.After(time.Second):
		t.Fatal("cache waiter ignored cancellation")
	}
	stopFirst()
	select {
	case <-firstDone:
	case <-time.After(time.Second):
		t.Fatal("cancelled cache fetch not joined")
	}
	if requests.Load() != 1 {
		t.Fatal("cancelled waiter issued new fetch")
	}
}
func TestToolsContextSourceGatewayExactCacheExpiry(t *testing.T) {
	var count atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { count.Add(1); w.WriteHeader(503) }))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	c := newToolsContext(h, io.Discard)
	now := time.Now()
	c.now = func() time.Time { return now }
	c.gatewayTools(context.Background(), false)
	now = now.Add(30*time.Second - time.Nanosecond)
	c.gatewayTools(context.Background(), false)
	if count.Load() != 1 {
		t.Fatal("source failure result not cached for30s")
	}
	now = now.Add(time.Nanosecond)
	c.gatewayTools(context.Background(), false)
	if count.Load() != 2 {
		t.Fatal("source30s boundary retained expired failure")
	}
}

func TestToolsContextSourceRequiredWorkspaceDefaultsOnlyWhenAbsent(t *testing.T) {
	calls := 0
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			io.WriteString(w, `{"enabled":["otto.search_codebase"]}`)
			return
		}
		calls++
		raw, _ := io.ReadAll(r.Body)
		want := `{"tool":"otto.search_codebase","arguments":{"query":"q","workspace_id":"ws"},"wait_seconds":15}`
		if calls == 2 {
			want = `{"tool":"otto.search_codebase","arguments":{"query":"q","workspace_id":null},"wait_seconds":15}`
		}
		if string(raw) != want {
			t.Errorf("source required workspace %s", raw)
		}
		io.WriteString(w, `{"decision":"allowed"}`)
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	c := newToolsContext(h, io.Discard)
	for _, args := range []string{`{"query":"q"}`, `{"query":"q","workspace_id":null}`} {
		if _, _, err := c.governedCall(context.Background(), "otto_search_codebase", toolsValue(t, args)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestToolsContextProfileNarrowsEnabledCapabilitiesAndKeepsLegacyAliases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled []string
		want    string
	}{
		{"otto_get_pr", []string{}, ""},
		{"otto_git_pr_review", []string{"otto.list_pr_reviews"}, "otto_git_pr_review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/mcp/gateway/tools" {
					io.WriteString(w, `{"tools":[]}`)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"enabled": tc.enabled, "profile": map[string]any{"ids": []string{"p"}, "label": "Only", "profiles": []any{map[string]any{"id": "p", "name": "Only", "include_tools": []string{tc.name}}}}})
			}))
			defer peer.Close()
			h := privateToolsHTTP(t, peer)
			h.creds.workspaceID = ptrString("ws")
			c := newToolsContext(h, io.Discard)
			tools, err := c.listTools(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if len(tools) != 0 {
					t.Fatalf("profile resurrected disabled capability: %v", tools)
				}
			} else if len(tools) != 1 || serverString(tools[0], "name") != tc.want {
				t.Fatalf("profile hid enabled legacy alias: %v", tools)
			}
		})
	}
}
