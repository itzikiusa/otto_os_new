package mcpstdio

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/orderedjson"
)

type toolsListChangedTransport func(*http.Request) (*http.Response, error)

func (f toolsListChangedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type toolsListChangedFrames chan string

func (frames toolsListChangedFrames) Write(raw []byte) (int, error) {
	frames <- string(raw)
	return len(raw), nil
}

func TestBoundToolsWireNotifiesOnceAfterVisibleProviderRetirement(t *testing.T) {
	const allowed, excluded = "mcp__fixture__allowed", "mcp__fixture__excluded"
	const enabled = `{"enabled":["otto.list_workspaces","otto.search_codebase","otto.ui_state"],"profile":{"ids":["fixture"],"label":"Fixture profile","profiles":[{"id":"fixture","name":"Fixture profile","groups":["external","context","ui"],"exclude_tools":["mcp__fixture__excluded"]}]}}`
	const rowAllowed = `{"name":"mcp__fixture__allowed","server_id":"saved-fixture","tool":"allowed"}`
	const rowExcluded = `{"name":"mcp__fixture__excluded","server_id":"saved-fixture","tool":"excluded"}`
	var phase, lastAdmitted, invokes, audits atomic.Int32
	gatewayReads := make(chan int32, 8)
	transport := toolsListChangedTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("X-Otto-Session") != "fixture-session" {
			t.Error("request bypassed the bound fixture authority")
		}
		status, body := http.StatusOK, "{}"
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /api/v1/mcp/otto-server/enabled?profiles=fixture":
			body = enabled
		case "GET /api/v1/mcp/gateway/tools?workspace_id=fixture-workspace":
			p := phase.Load()
			if p != 0 && p != lastAdmitted.Load() {
				t.Error("a refused call started a saved-catalog refresh")
			}
			switch p {
			case 0:
				body = `{"tools":[` + rowAllowed + `,` + rowExcluded + `]}`
			case 1:
				body = `{"tools":[` + rowAllowed + `]}`
			default:
				body = `{"tools":[]}`
			}
			gatewayReads <- p
		case "POST /api/v1/mcp/otto-tools/invoke":
			var req struct{ Tool string }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error("invalid governed fixture request")
			}
			switch req.Tool {
			case "otto.search_codebase":
				body = `{"decision":"allowed","executed":true,"content":[]}`
			case "otto.ui_state":
				body = `{"decision":"allowed","executed":true,"ui_granted":true,"content":[]}`
			default:
				t.Error("unexpected invocation left the fixture")
			}
			invokes.Add(1)
			lastAdmitted.Store(phase.Load())
		case "POST /api/v1/mcp/tool-calls":
			audits.Add(1)
			status, body = http.StatusNoContent, ""
		default:
			t.Error("unexpected fixture route")
			status = http.StatusNotFound
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	c := newToolsContext(&toolsHTTP{base: "http://127.0.0.1:1", client: &http.Client{Transport: transport}, creds: toolsCredentials{
		token: "fixture", sessionID: ptrString("fixture-session"), workspaceID: ptrString("fixture-workspace"), profiles: ptrString("fixture"),
	}}, io.Discard)
	c.now = func() time.Time { return time.Unix(31*int64(phase.Load()), 0) }
	input, requests := io.Pipe()
	frames := make(toolsListChangedFrames, 16)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- c.serveTools(ctx, ToolsIO{
			Reader: input, Writer: frames, InterruptRead: func() { _ = input.Close() }, InterruptWrite: func() {},
		}, "fixture")
	}()
	t.Cleanup(func() {
		cancel()
		_ = requests.Close()
		_ = input.Close()
		<-done
	})
	send := func(request string) {
		t.Helper()
		if _, err := io.WriteString(requests, request+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	read := func(id string) any {
		t.Helper()
		select {
		case raw := <-frames:
			value := toolsValue(t, raw)
			if serverString(value, "jsonrpc") != "2.0" || serverString(value, "id") != id {
				t.Fatalf("unexpected frame for %q: %s", id, raw)
			}
			return value
		case <-time.After(2 * time.Second):
			t.Fatalf("missing frame for %q", id)
			return nil
		}
	}
	readGateway := func(want int32) {
		t.Helper()
		select {
		case p := <-gatewayReads:
			if p != want {
				t.Fatalf("catalog read at phase %d, want %d", p, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("admitted call did not refresh saved inventory after its cache expired")
		}
		// Keep the fixture clock fixed until the fetched gateway cache is stamped.
		select {
		case c.gatewayLock <- struct{}{}:
			<-c.gatewayLock
		case <-time.After(2 * time.Second):
			t.Fatal("catalog cache did not finish updating")
		}
	}
	checkList := func(id string, wantAllowed bool) {
		t.Helper()
		send(`{"id":"` + id + `","method":"tools/list"}`)
		rows, ok := serverValue(serverValue(read(id), "result"), "tools").([]any)
		if !ok {
			t.Fatal("missing tools array")
		}
		var provider, generic bool
		for _, row := range rows {
			switch serverString(row, "name") {
			case allowed:
				provider = true
			case "otto_list_workspaces":
				generic = true
			case excluded:
				t.Fatal("excluded provider appeared in normal profile listing")
			}
		}
		if provider != wantAllowed || !generic {
			t.Fatal("provider retirement changed the wrong part of the catalog")
		}
	}
	call := func(id, tool string, wantFailure bool) {
		t.Helper()
		send(`{"id":"` + id + `","method":"tools/call","params":{"name":"` + tool + `","arguments":{"query":"fixture"}}}`)
		failed, ok := serverValue(serverValue(read(id), "result"), "isError").(bool)
		if !ok || failed != wantFailure {
			t.Fatal("unexpected governed response")
		}
	}
	send(`{"id":"init","method":"initialize"}`)
	capabilities := serverValue(serverValue(read("init"), "result"), "capabilities")
	if serverValue(serverValue(capabilities, "tools"), "listChanged") != true {
		t.Fatal("session handshake lost listChanged")
	}
	checkList("first", true)
	readGateway(0)
	phase.Store(1) // The profile hides this provider already.
	call("refused", excluded, true)
	call("hidden-retirement", "otto_search_codebase", false)
	readGateway(1)
	phase.Store(2) // Retire the visible provider before the next admitted call.
	call("visible-retirement", "otto_search_codebase", false)
	readGateway(2)
	checkNotice := func() {
		t.Helper()
		notice, ok := read("").(*orderedjson.Object)
		if !ok {
			t.Fatal("catalog notification is not an object")
		}
		_, hasID := notice.Get("id")
		if hasID || notice.Len() != 2 || serverString(notice, "method") != "notifications/tools/list_changed" {
			t.Fatal("wrong catalog notification envelope")
		}
	}
	checkNotice()
	// The existing fast UI grant notification must cover the same list change.
	send(`{"id":"ui-grant","method":"tools/call","params":{"name":"otto_ui_state"}}`)
	checkNotice()
	if serverValue(serverValue(read("ui-grant"), "result"), "isError") != false {
		t.Fatal("UI grant result changed")
	}
	call("unchanged", "otto_search_codebase", false)
	checkList("last", false)
	_ = requests.Close()
	if err := <-done; err != nil || invokes.Load() != 4 || audits.Load() != 1 || len(frames) != 0 || len(gatewayReads) != 0 {
		t.Fatalf("unexpected wire work: %v, invokes=%d audits=%d extra frames=%d extra reads=%d", err, invokes.Load(), audits.Load(), len(frames), len(gatewayReads))
	}
}
