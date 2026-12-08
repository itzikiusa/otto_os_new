//go:build !otto_mcp_provider_disabled

package mcphttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
)

func TestMountedSavedMCPCatalogAcceptedProjectionTrace(t *testing.T) {
	const tool = "synthetic_catalog_private_marker"
	const landing = "/api/v1/mcp/servers/{id}"
	const operation = "mcp.catalog.project"
	const accepted = `[{"name":"` + tool + `","title":null,"description":null,"input_schema":{"type":"object"},"annotations":null}]`

	reply, available, projections := accepted, true, 0
	f := newFixtureWithCatalog(t, func(_ context.Context, _ []byte) ([]byte, bool) {
		projections++
		return []byte(reply), available
	}, nil)
	server := createServer(t, f)
	path := "/api/v1/mcp/servers/" + server.ID
	if err := mcprepo.NewTools(f.store).UpsertDiscovered(t.Context(), server.ID, []mcp.DiscoveredTool{{
		Name: tool, InputSchema: map[string]any{"type": "object"}, RiskLabel: "read", InjectionRisk: "low",
	}}); err != nil {
		t.Fatal(err)
	}
	if response := f.request(t, "root", http.MethodPatch, path, `{"enabled":true}`); response.Code != http.StatusOK {
		t.Fatalf("enable fixture server: %d", response.Code)
	}

	sink := &sseTraceSink{enabled: true}
	handler := telemetryrequest.Wrap(f.handler, func() telemetry.SpanSink { return sink })
	read := func(user string, status, wantStarts int, wantAccepted bool) string {
		t.Helper()
		countBefore := projections
		sink.spans = nil
		response := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://fixture"+path, nil)
		req.Header.Set("Authorization", "Bearer "+f.tokens[user])
		handler.ServeHTTP(response, req)
		if response.Code != status || projections-countBefore != wantStarts {
			t.Fatalf("unexpected saved view: status=%d project attempts=%d", response.Code, projections-countBefore)
		}
		if !sink.enabled {
			if len(sink.spans) != 0 {
				t.Error("opt-out retained trace spans")
			}
			return response.Body.String()
		}
		spanCount := 1
		if wantAccepted {
			spanCount++
		}
		if len(sink.spans) != spanCount {
			t.Errorf("want %d saved catalog spans, got %d", spanCount, len(sink.spans))
			return response.Body.String()
		}
		parent := sink.spans[len(sink.spans)-1]
		if parent.Kind != "server" || parent.Attributes["http.route"] != landing {
			t.Error("missing ordinary route span")
		}
		if wantAccepted {
			child := sink.spans[0]
			if child.Name != operation || child.Kind != "client" || child.Component != "mcp" ||
				child.Status != "ok" || child.ParentSpanID == nil || *child.ParentSpanID != parent.SpanID ||
				child.TraceID != parent.TraceID || len(child.Attributes) != 0 {
				t.Error("accepted worker reply did not produce the exact allowed child span")
			}
		}
		raw, err := json.Marshal(sink.spans)
		if err != nil || strings.Contains(string(raw), tool) || strings.Contains(string(raw), server.ID) ||
			strings.Contains(string(raw), "synthetic-header") || strings.Contains(string(raw), "synthetic-env") {
			t.Error("trace carries saved data or credential material")
		}
		return response.Body.String()
	}

	first := read("root", http.StatusOK, 1, true)
	reply = strings.Replace(accepted, tool, "untrusted_replacement", 1)
	if fallback := read("root", http.StatusOK, 1, false); fallback != first {
		t.Error("rejected reply changed the normal fallback")
	}
	available = false
	if fallback := read("root", http.StatusOK, 1, false); fallback != first {
		t.Error("declined projection changed the normal fallback")
	}
	read("outsider", http.StatusForbidden, 0, false)
	sink.enabled, available, reply = false, true, accepted
	if optOut := read("root", http.StatusOK, 1, false); optOut != first {
		t.Error("telemetry opt-out changed the saved view")
	}
}
