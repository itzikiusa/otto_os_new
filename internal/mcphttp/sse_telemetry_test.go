//go:build !otto_mcp_provider_disabled

package mcphttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"strings"
	"sync/atomic"
	"testing"
)

type sseTraceSink struct {
	enabled bool
	spans   []telemetry.SpanRecord
}

func (s *sseTraceSink) Enabled() bool                    { return s.enabled }
func (s *sseTraceSink) Record(span telemetry.SpanRecord) { s.spans = append(s.spans, span) }

func TestGovernedSSEInvokeRecordsOutcomeWithoutLeakingRequestData(t *testing.T) {
	const secret = "fixture-secret-header-3a44"
	const marker = "private-fixture-argument-3a44"
	const tool = "private_fixture_tool_3a44"
	var calls atomic.Int32
	stop := make(chan struct{})
	replies := make(chan string, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Fixture-Key") != secret || r.Header.Get("traceparent") != "" {
			t.Error("peer credential or trace isolation changed")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/events" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			fmt.Fprint(w, "event: endpoint\ndata: /messages\n\n")
			flusher.Flush()
			for {
				select {
				case message := <-replies:
					if message == "" {
						return
					}
					fmt.Fprintf(w, "data: %s\n\n", message)
					flusher.Flush()
				case <-r.Context().Done():
					return
				case <-stop:
					return
				}
			}
		}
		var request struct {
			ID     int
			Method string
			Params struct {
				Name      string
				Arguments struct{ Mode, Marker string }
			}
		}
		if r.URL.Path != "/messages" || r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("unexpected SSE request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		w.(http.Flusher).Flush()
		switch request.Method {
		case "initialize":
			replies <- `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","capabilities":{},"serverInfo":{"name":"fixture","version":"1"}}}`
		case "notifications/initialized":
		case "tools/call":
			calls.Add(1)
			if request.Params.Name != tool || request.Params.Arguments.Marker != marker {
				t.Error("governed call changed its tool or body")
			}
			if request.Params.Arguments.Mode == "drop" {
				replies <- ""
				return
			}
			replies <- fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"isError":%t,"content":[{"type":"text","text":%q}]}}`,
				request.ID, request.Params.Arguments.Mode == "error", marker)
		default:
			t.Errorf("unexpected RPC method %q", request.Method)
		}
	}))
	t.Cleanup(func() { close(stop); peer.Close() })

	f := newFixture(t)
	payload := fmt.Sprintf(`{"name":"private fixture server","transport":"sse","url":%q,"secret_headers":{"X-Fixture-Key":%q},"injection_risk":"low","default_tool_access":"allow","enabled":true}`, peer.URL+"/events", secret)
	created := f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp/servers", payload)
	var server mcp.ServerDetail
	if created.Code != http.StatusOK || json.Unmarshal(created.Body.Bytes(), &server) != nil || server.ID == "" {
		t.Fatalf("saved SSE fixture failed: %d %s", created.Code, created.Body.String())
	}
	if err := mcprepo.NewTools(f.store).UpsertDiscovered(context.Background(), server.ID, []mcp.DiscoveredTool{{
		Name: tool, RiskLabel: "read", InjectionRisk: "low", InputSchema: map[string]any{},
		Annotations: map[string]any{"readOnlyHint": true},
	}}); err != nil {
		t.Fatal(err)
	}

	sink := &sseTraceSink{enabled: true}
	handler := telemetryrequest.Wrap(f.handler, func() telemetry.SpanSink { return sink })
	path := "/api/v1/mcp/servers/" + server.ID + "/tools/" + tool + "/invoke"
	invoke := func(user, mode string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"arguments":{"mode":%q,"marker":%q}}`, mode, marker)
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+f.tokens[user])
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	for index, mode := range []string{"ok", "error", "drop"} {
		start := len(sink.spans)
		response := invoke("root", mode)
		var body struct {
			Executed bool
			IsError  bool `json:"is_error"`
			Decision string
		}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &body) != nil ||
			!body.Executed || body.Decision != "allowed" || body.IsError != (mode != "ok") {
			t.Fatalf("%s changed the ordinary response: %d %s", mode, response.Code, response.Body.String())
		}
		if calls.Load() != int32(index+1) {
			t.Fatalf("%s posted %d calls after %d expected deliveries", mode, calls.Load(), index+1)
		}
		spans := sink.spans[start:]
		if len(spans) != 2 {
			t.Errorf("%s got %d spans, want a transport child and its HTTP parent", mode, len(spans))
			continue
		}
		child, parent := spans[0], spans[1]
		want := "ok"
		if mode != "ok" {
			want = "error"
		}
		if child.Name != "mcp.sse.invoke" || child.Kind != "client" || child.Component != "mcp" ||
			child.Status != want || child.ParentSpanID == nil || *child.ParentSpanID != parent.SpanID ||
			child.TraceID != parent.TraceID || parent.Status != "ok" || len(child.Attributes) != 0 {
			t.Errorf("%s unexpected child/parent: %#v %#v", mode, child, parent)
		}
		raw, err := json.Marshal(spans)
		if err != nil || strings.Contains(string(raw), secret) || strings.Contains(string(raw), marker) ||
			strings.Contains(string(raw), tool) || strings.Contains(string(raw), peer.URL) {
			t.Errorf("%s emitted unfiltered request data or invalid spans: %v", mode, err)
		}
	}
	start := len(sink.spans)
	if response := invoke("viewer", "ok"); response.Code != http.StatusForbidden || calls.Load() != 3 ||
		len(sink.spans) != start+1 || sink.spans[start].Kind != "server" {
		t.Fatal("scope denial should produce only the ordinary HTTP boundary and no peer post")
	}
	sink.enabled = false
	start = len(sink.spans)
	if response := invoke("root", "ok"); response.Code != 200 || calls.Load() != 4 || len(sink.spans) != start {
		t.Fatal("consent-off call should complete with no spans")
	}
	var count, ok int
	if err := f.store.Reader.QueryRow(`SELECT count(*), sum(ok) FROM mcp_call_log`).Scan(&count, &ok); err != nil || count != 4 || ok != 2 {
		t.Fatalf("audit results changed: %d calls, %d successes, %v", count, ok, err)
	}
}
