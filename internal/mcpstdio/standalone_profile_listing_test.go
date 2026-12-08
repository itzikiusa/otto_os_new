package mcpstdio

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/valuejson"
	"strings"
	"testing"
)

type standaloneProfileListTransport func(*http.Request) (*http.Response, error)

func (f standaloneProfileListTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestServerListUsesScopedProjectionAndKeepsExplicitProfile(t *testing.T) {
	const base, extra = "otto.list_workspaces", "otto.list_workflows"
	const initialized = `{"jsonrpc":"2.0","id":"init","result":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"otto","version":"fixture-version"}}}`
	// Host metadata is not substituted for the public local catalog. Return the
	// two known tools out of order with a foreign alias between them.
	const broad = `[{"name":"otto.list_workflows","description":"host-only"},{"name":"mcp__fixture__inert"},{"name":"otto.list_workspaces","inputSchema":null}]`
	const narrow = `[{"name":"otto.list_workspaces","description":"host-only"}]`
	for _, tc := range []struct {
		name, query, rows string
		legacyOrder       bool
		want              []string
	}{
		{"scoped omitted profile", "", narrow, false, []string{base}},
		{"full profile stays scoped", "full", narrow, false, []string{base}},
		{"saved profile further narrows scope", "fixture-profile,other", "[]", false, nil},
		{"older host authenticated response", "full", narrow, true, []string{base}},
		{"unrestricted locally ordered source descriptors", "", broad, false, []string{base, extra}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hostRequests int
			transport := standaloneProfileListTransport(func(r *http.Request) (*http.Response, error) {
				hostRequests++
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/mcp/http" ||
					r.Header.Get("Authorization") != "Bearer fixture-token" || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("listing left the authenticated outward projection: %s %s", r.Method, r.URL.Path)
				}
				wantQuery := ""
				if tc.query != "" {
					wantQuery = "profile=" + tc.query
				}
				if r.URL.RawQuery != wantQuery {
					t.Errorf("forwarded profile query=%q, want %q", r.URL.RawQuery, wantQuery)
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != `{"jsonrpc":"2.0","id":"stdio-tools-list","method":"tools/list"}` {
					t.Error("unexpected outward metadata request")
				}
				reply := `{"jsonrpc":"2.0","id":"stdio-tools-list","result":{"tools":` + tc.rows + `}}`
				if tc.legacyOrder {
					reply = `{"id":"stdio-tools-list","jsonrpc":"2.0","result":{"tools":[{"description":"old","inputSchema":{},"name":"otto.list_workspaces"}]}}`
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(reply))}, nil
			})
			options, closed := serverOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture-token", "OTTO_MCP_BASE": "http://127.0.0.1:1"})
			options.HTTPClient = func(context.Context) (*http.Client, func(), error) {
				return &http.Client{Transport: transport}, func() { closed.Add(1) }, nil
			}
			if tc.query != "" {
				options.Args = []string{"--profile=" + tc.query}
			}
			input := strings.NewReader(`{"jsonrpc":"2.0","id":"init","method":"initialize"}` + "\n" +
				`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
				`{"jsonrpc":"2.0","id":"list","method":"tools/list"}` + "\n")
			var output bytes.Buffer
			if err := RunServer(t.Context(), input, &output, options); err != nil {
				t.Fatal(err)
			}
			frames := bytes.Split(bytes.TrimSuffix(output.Bytes(), []byte{'\n'}), []byte{'\n'})
			if len(frames) != 2 || string(frames[0]) != initialized || hostRequests != 1 || closed.Load() != 1 {
				t.Fatal("handshake, notification silence, authorization request count or client ownership changed")
			}
			type descriptor struct {
				Name        any `json:"name"`
				Description any `json:"description"`
				InputSchema any `json:"inputSchema"`
			}
			rows := make([]descriptor, 0, len(tc.want))
			for _, name := range tc.want {
				for _, spec := range outward.ToolSpecs() {
					if spec["name"] == name {
						rows = append(rows, descriptor{spec["name"], spec["description"], spec["inputSchema"]})
					}
				}
			}
			raw, err := valuejson.Marshal(rows)
			if err != nil || !json.Valid(raw) || len(rows) != len(tc.want) {
				t.Fatal("invalid expected wire schema")
			}
			want := `{"jsonrpc":"2.0","id":"list","result":{"tools":` + string(raw) + `}}`
			if string(frames[1]) != want {
				t.Fatalf("tool scope, local schema or order changed: %s", frames[1])
			}
		})
	}
}
