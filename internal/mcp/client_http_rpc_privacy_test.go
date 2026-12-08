//go:build !otto_mcp_provider_disabled

package mcp

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type rpcErrorFixtureTransport func(*http.Request) (*http.Response, error)

func (f rpcErrorFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestHTTPRPCErrorOmitsUntrustedProviderPayload(t *testing.T) {
	const synthetic = "inert-provider-echo"
	for _, fixture := range []struct {
		name        string
		contentType string
		payload     string
		wantError   string
	}{
		{"json", "application/json",
			`{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"inert-provider-echo","data":{"credential":"inert-provider-echo"}}}`,
			"MCP HTTP JSON-RPC error (code -32602)"},
		{"streamable", "text/event-stream",
			"data: " + `{"jsonrpc":"2.0","id":2,"error":{"code":-32001,"message":"inert-provider-echo","data":"inert-provider-echo"}}` + "\n\n",
			"MCP HTTP JSON-RPC error (code -32001)"},
		{"nonstandard-code", "application/json",
			`{"jsonrpc":"2.0","id":2,"error":{"code":123456,"message":"inert-provider-echo"}}`,
			"MCP HTTP JSON-RPC error"},
		{"success", "application/json",
			`{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"inert-provider-echo"}]}}`, ""},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			calls := 0
			transport := Transport{Kind: "http", URL: "http://fixture.invalid/mcp",
				Headers: map[string]string{"X-Fixture": synthetic}}
			httpClient := &http.Client{Transport: rpcErrorFixtureTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				r.Body.Close()
				if r.Method != http.MethodPost || r.Header.Get("X-Fixture") != synthetic {
					t.Error("synthetic remote call lost its configured request headers")
				}
				return &http.Response{StatusCode: http.StatusOK,
					Header: http.Header{"Content-Type": {fixture.contentType}},
					Body:   io.NopCloser(strings.NewReader(fixture.payload))}, nil
			})}
			session := &liveSession{nextID: 2, http: httpClient}
			result, retry, err := session.run(context.Background(), transport, map[string]any{"method": "tools/call"})
			if calls != 1 || retry {
				t.Fatal("provider call was not terminal after one delivery")
			}
			if fixture.wantError == "" {
				content, ok := clientObject(result)["content"].([]any)
				if err != nil || !ok || len(content) != 1 || clientObject(content[0])["text"] != synthetic {
					t.Fatal("a valid provider result was changed")
				}
				return
			}
			if err == nil || err.Error() != fixture.wantError {
				t.Fatal("HTTP JSON-RPC failure did not expose only its fixed public status and safe code")
			}
		})
	}
}
