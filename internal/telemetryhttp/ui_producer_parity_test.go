package telemetryhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"otto/internal/telemetry"
)

func TestIngestCurrentDesktopSpans(t *testing.T) {
	handler, service, _ := fixture(t, true)
	navigation := telemetry.NewSpanRecord("ui.navigation", "home", 12)
	navigation.Attributes = map[string]any{"otto.device": "desktop", "otto.route": "/home"}
	render := telemetry.NewSpanRecord("ui.render", "containers", 4)
	render.Attributes = map[string]any{"otto.route": "/containers"}
	ci := telemetry.NewSpanRecord("ui.render", "ci", 2)
	spans := []telemetry.SpanRecord{navigation, render, ci}
	operations := []struct {
		name      string
		component string
	}{
		{"ui.thread.open", "threads"},
		{"ui.thread.send", "threads"},
		{"ui.highlight", "ide"},
		{"ui.ide.open", "ide"},
		{"ui.ide.inlay", "ide"},
		{"ui.ide.semantic_tokens", "ide"},
		{"ui.ide.lsp_connect", "ide"},
		{"ui.ide.tab_switch", "ide"},
	}
	for _, operation := range operations {
		spans = append(spans, telemetry.NewSpanRecord(operation.name, operation.component, 1))
	}
	send := func(batch []telemetry.SpanRecord, status, accepted int) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"spans": batch})
		if err != nil {
			t.Fatal(err)
		}
		response := request(handler, "POST", "/telemetry/ingest", string(raw), "application/json")
		if response.Code != status {
			t.Fatalf("HTTP %d, want %d: %s", response.Code, status, response.Body.String())
		}
		if status == http.StatusOK {
			var result struct {
				Accepted int `json:"accepted"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.Accepted != accepted {
				t.Fatalf("want %d accepted spans: %s (%v)", accepted, response.Body.String(), err)
			}
		}
	}

	send(spans, http.StatusOK, 0)
	if queued := service.Status().Queued; queued != 0 {
		t.Fatalf("recorded %d spans before consent", queued)
	}
	cfg := service.Config()
	cfg.Enabled = true
	if err := service.Configure(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	invalid := map[string]map[string]any{
		"arbitrary device": {"otto.device": "device-identifier"},
		"query":            {"otto.route": "/home?token=fixture"},
		"id":               {"otto.route": "/threads/deadbeef"},
		"many digits":      {"otto.route": "/threads/name12345"},
		"extra segments":   {"otto.route": "/settings/workspace/allowed/extra"},
		"empty segment":    {"otto.route": "/home//tab"},
		"trailing slash":   {"otto.route": "/home/"},
		"oversized label":  {"otto.route": "/" + strings.Repeat("a", 25)},
		"server route":     {"http.route": "/api/v1/sessions"},
	}
	for name, attrs := range invalid {
		t.Run(name, func(t *testing.T) {
			bad := telemetry.NewSpanRecord("ui.navigation", "home", 1)
			bad.Attributes = attrs
			send([]telemetry.SpanRecord{navigation, bad}, http.StatusBadRequest, 0)
			if queued := service.Status().Queued; queued != 0 {
				t.Fatalf("queued %d spans from an invalid batch", queued)
			}
		})
	}
	send(spans, http.StatusOK, len(spans))
	if queued := service.Status().Queued; queued != uint64(len(spans)) {
		t.Fatalf("queued %d spans, want %d", queued, len(spans))
	}
}
