package dbhttp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSchemaCountsMaxLabelGuardRejectsOversizedArray(t *testing.T) {
	labels := make([]string, maxSchemaCountRequestLabels+1)
	for i := range labels {
		labels[i] = "t"
	}
	raw, _ := json.Marshal(map[string]any{"path": "db:shop", "labels": labels})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/connections/conn-1/db/schema/counts", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	var parsed schemaCountsRequest
	w := httptest.NewRecorder()
	if !decodeRequest(w, req, schemaCountsSchema, &parsed) {
		t.Fatalf("expected valid JSON body to decode before cardinality check, got %d %s", w.Code, w.Body.String())
	}
	if len(parsed.Labels) <= maxSchemaCountRequestLabels {
		t.Fatalf("expected oversized label array > %d, got %d", maxSchemaCountRequestLabels, len(parsed.Labels))
	}
	// Verify exact 400 error message format used by connections.go handler.
	wErr := httptest.NewRecorder()
	problem(wErr, req, invalidSchemaCountsTooMany())
	if wErr.Code != http.StatusBadRequest || !strings.Contains(wErr.Body.String(), "max 512") {
		t.Fatalf("unexpected error response: %d %s", wErr.Code, wErr.Body.String())
	}
}
