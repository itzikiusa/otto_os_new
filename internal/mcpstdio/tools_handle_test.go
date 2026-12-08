package mcpstdio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/orderedjson"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestToolsHandleSourceNativeAuditOffReplyPathAndRedaction(t *testing.T) {
	auditStarted := make(chan struct{})
	release := make(chan struct{})
	var audits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/mcp/tool-calls" {
			audits.Add(1)
			raw, _ := io.ReadAll(r.Body)
			if r.Header.Get("Authorization") != "Bearer synthetic-session" || r.Header.Get("X-Otto-Session") != "native-session" || strings.Contains(string(raw), "synthetic-never-leave") {
				t.Error("audit identity/redaction changed")
			}
			if !strings.Contains(string(raw), `"tool":"otto_usage_summary"`) || !strings.Contains(string(raw), `"ok":true`) || !strings.Contains(string(raw), `"rows":1`) {
				t.Error("audit projection changed")
			}
			close(auditStarted)
			<-release
			w.WriteHeader(204)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		request := toolsValue(t, string(raw))
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/mcp/otto-tools/invoke" || serverString(request, "tool") != "otto.get_usage_summary" || serverString(serverValue(request, "arguments"), "password") != "synthetic-never-leave" {
			t.Error("native call lost canonical identity or semantic arguments")
		}
		io.WriteString(w, `{"decision":"allowed","executed":true,"content":[1]}`)
	}))
	defer peer.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	c := newToolsContext(privateToolsHTTP(t, peer), io.Discard)
	done := make(chan any, 1)
	go func() {
		response, err := c.handle(context.Background(), toolsValue(t, `{"id":1,"method":"tools/call","params":{"name":"otto_usage_summary","arguments":{"password":"synthetic-never-leave"}}}`), "version")
		if err != nil {
			t.Error(err)
		}
		done <- response
	}()
	select {
	case response := <-done:
		if serverValue(response, "result") == nil {
			t.Error("reply missing")
		}
		result := serverValue(response, "result")
		failed, ok := serverValue(result, "isError").(bool)
		content, _ := serverValue(result, "content").([]any)
		if !ok || failed || len(content) != 1 {
			t.Fatal("native audit test received error/missing payload")
		}
		payload, _ := orderedjson.Marshal(toolsValue(t, serverString(content[0], "text")))
		if string(payload) != `[1]` {
			t.Fatal("native successful payload lost", string(payload))
		}
	case <-time.After(time.Second):
		t.Fatal("audit blocked tool reply")
	}
	<-auditStarted
	close(release)
	c.drainAudit(context.Background())
	if audits.Load() != 1 {
		t.Fatal("native call not audited once")
	}
}
func TestToolsHandleSourceReviewerBoundReadAndMutationRefusal(t *testing.T) {
	var reads, audits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/v1/mcp/tool-calls" {
			audits.Add(1)
			w.WriteHeader(204)
			return
		}
		reads.Add(1)
		want := `{"tool":"otto.vault_read","arguments":{"workspace_id":"trusted","vault_id":1,"path":"note"}}`
		if string(raw) != want || r.URL.Path != "/api/v1/mcp/otto-tools/invoke" {
			t.Errorf("source reviewer authority %s %s", r.URL, raw)
		}
		io.WriteString(w, `{"decision":"allowed","executed":true,"content":{"markdown":"text"}}`)
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("trusted")
	h.creds.source = ptrString("vault-docs-review")
	h.creds.profiles = ptrString("must-be-bypassed")
	c := newToolsContext(h, io.Discard)
	for _, name := range []string{"otto_vault_read", "otto_vault_write", "otto_api_execute"} {
		msg := serverObject(orderedjson.Entry{Key: "id", Value: 1}, orderedjson.Entry{Key: "method", Value: "tools/call"}, orderedjson.Entry{Key: "params", Value: serverObject(orderedjson.Entry{Key: "name", Value: name}, orderedjson.Entry{Key: "arguments", Value: toolsValue(t, `{"workspace_id":"spoof","vault_id":1,"path":"note"}`)})})
		response, err := c.handle(context.Background(), msg, "v")
		if err != nil || response == nil {
			t.Fatal(err)
		}
	}
	c.drainAudit(context.Background())
	if reads.Load() != 1 || audits.Load() != 1 {
		t.Fatalf("reviewer mutation caused HTTP/audit reads%d audits%d", reads.Load(), audits.Load())
	}
}
func TestToolsHandleSourceProfileDenialAuditedAndNoIDSilent(t *testing.T) {
	var audit, invoke atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/mcp/otto-server/enabled":
			io.WriteString(w, `{"enabled":[],"profile":{"ids":["p"],"label":"Only","profiles":[{"id":"p","name":"Only","include_tools":["otto_get_pr"]}]}}`)
		case "/api/v1/mcp/tool-calls":
			audit.Add(1)
			w.WriteHeader(204)
		default:
			invoke.Add(1)
			t.Error("profile denied call reached backend")
		}
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.profiles = ptrString("p")
	c := newToolsContext(h, io.Discard)
	response, err := c.handle(context.Background(), toolsValue(t, `{"id":null,"method":"tools/call","params":{"name":"otto_usage_summary"}}`), "v")
	if err != nil || response == nil {
		t.Fatal(err)
	}
	result := serverValue(response, "result")
	if failed, _ := serverValue(result, "isError").(bool); !failed {
		t.Fatal("profile denial not tool-level error")
	}
	response, err = c.handle(context.Background(), toolsValue(t, `{"method":"tools/call","params":{"name":"otto_usage_summary"}}`), "v")
	if err != nil || response != nil {
		t.Fatal("notification answered")
	}
	c.drainAudit(context.Background())
	if audit.Load() != 1 || invoke.Load() != 0 {
		t.Fatal("profile/noid audit ordering changed")
	}
}
func TestToolsHandleSourceTaskDropDoesNotAuditAndPingHealthy(t *testing.T) {
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/v1/git/repos/resolve" {
			t.Error("task drop unexpectedly audited")
		}
		io.WriteString(w, `{"repo":{"id":"r"}}`)
	}))
	defer peer.Close()
	c := newToolsContext(privateToolsHTTP(t, peer), io.Discard)
	response, err := c.handle(context.Background(), toolsValue(t, `{"id":1,"method":"tools/call","params":{"name":"otto_comment_pr","arguments":[]}}`), "v")
	if response != nil || !isSourceTaskDrop(err) {
		t.Fatal("source request task did not end without reply")
	}
	response, err = c.handle(context.Background(), toolsValue(t, `{"id":2,"method":"ping"}`), "v")
	if err != nil || response == nil {
		t.Fatal("outer handler poisoned by task drop")
	}
	c.drainAudit(context.Background())
	if calls.Load() != 1 {
		t.Fatal("task drop added audit")
	}
}
