package workflowhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"otto/internal/workflows"
)

type workflowRunMemorySink chan telemetry.SpanRecord

func (workflowRunMemorySink) Enabled() bool { return true }

func (s workflowRunMemorySink) Record(span telemetry.SpanRecord) { s <- span }

func (s workflowRunMemorySink) RecordDuringConsent() func(telemetry.SpanRecord) { return s.Record }

func TestManualWorkflowRunTelemetryRetainsOnlyAuthorizedTerminalChild(t *testing.T) {
	f := setup(t)
	body := `{"name":"private-observation-graph","graph":{"nodes":[{"id":"log","kind":"log"}],"edges":[]}}`
	wf := decode[workflows.Workflow](t, req(t, f, http.MethodPost, "/workspaces/"+f.ws+"/workflows", body))
	sink := make(workflowRunMemorySink, 8)
	h := telemetryrequest.Wrap(f.h, func() telemetry.SpanSink { return sink })
	perform := func(role string, parent telemetry.SpanRecord) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/"+wf.ID+"/run",
			strings.NewReader(`{"input":{"fixture":"private-input-marker"}}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer inert-header-marker")
		r.Header.Set("X-User", role)
		r.Header.Set("traceparent", "00-"+parent.TraceID+"-"+parent.SpanID+"-01")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	forbiddenParent := telemetry.NewSpanRecord("ui.navigation", "workflows", 0)
	if w := perform("other", forbiddenParent); w.Code != http.StatusForbidden {
		t.Fatalf("foreign workspace status %d", w.Code)
	}
	if rows, e := f.store.ListRuns(context.Background(), wf.ID); e != nil || len(rows) != 0 {
		t.Fatalf("denied action admitted durable work: rows=%d err=%v", len(rows), e)
	}

	parent := telemetry.NewSpanRecord("ui.navigation", "workflows", 0)
	response := perform("owner", parent)
	run := decode[workflows.WorkflowRun](t, response)
	header := strings.Split(response.Header().Get("traceparent"), "-")
	if len(header) != 4 || header[1] != parent.TraceID || !telemetry.ValidID(header[2], 16) {
		t.Fatal("ordinary response lost the request trace")
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	var span telemetry.SpanRecord
	for span.Name == "" {
		select {
		case next := <-sink:
			if next.TraceID == forbiddenParent.TraceID && next.Kind != "server" {
				t.Fatal("denied action emitted a driver span")
			}
			if next.Name == "workflows.run" {
				span = next
			}
		case <-deadline.C:
			t.Fatal("authorized workflow committed without a correlated terminal span")
		}
	}
	if span.Kind != "internal" || span.Status != "ok" || span.TraceID != parent.TraceID || span.ParentSpanID == nil ||
		*span.ParentSpanID != header[2] || span.Component != "workflows" || len(span.Attributes) != 0 ||
		span.Validate() != nil {
		t.Fatalf("unexpected terminal span: %+v", span)
	}
	final, e := f.store.GetRun(context.Background(), run.ID)
	if e != nil || final.Status != workflows.RunSuccess || final.FinishedAt == nil ||
		final.CreatedBy == nil || *final.CreatedBy != f.owner.ID || final.WorkspaceID != f.ws {
		t.Fatal("observation preceded the terminal commit, or changed ownership")
	}
	encoded, e := json.Marshal(span)
	if e != nil {
		t.Fatal(e)
	}
	for _, private := range []string{"private-input-marker", "inert-header-marker", f.owner.ID, f.ws, wf.ID, run.ID} {
		if strings.Contains(string(encoded), private) {
			t.Fatalf("ordinary run observation exposed a fixture value")
		}
	}
	f.service.Close()
	for len(sink) > 0 {
		if extra := <-sink; extra.Name == "workflows.run" {
			t.Fatal("driver completion emitted twice")
		}
	}
}
