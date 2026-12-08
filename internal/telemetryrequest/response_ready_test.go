package telemetryrequest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/telemetry"
	"testing"
)

func TestExplicitResponseReadyKeepsFirstEstablishedStatusAfterCancelAndRepeatedMarker(t *testing.T) {
	sink := &boundarySink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SelectedRoute(r, "/api/v1/k8s/clusters/{id}/logs")
		w.WriteHeader(200)
		ResponseReady(r.Context(), 200)
		spans := sink.snapshot()
		if len(spans) != 1 || spans[0].Status != "ok" || spans[0].Attributes["http.response.status_code"] != 200 {
			t.Fatalf("not finalized at actual explicit response construction: %+v", spans)
		}
		cancel()
		ResponseReady(r.Context(), 503)
		_, _ = w.Write([]byte("original body"))
	}), func() telemetry.SpanSink { return sink })
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/k8s/clusters/private/logs", nil).WithContext(ctx))
	if spans := sink.snapshot(); len(spans) != 1 || spans[0].Status != "ok" || spans[0].Attributes["http.response.status_code"] != 200 {
		t.Fatal("later cancellation/marker duplicated or replaced span", spans)
	}
	if w.Body.String() != "original body" {
		t.Fatal("body changed")
	}
}
func TestResponseReadyCannotTurnCancelledEstablishmentInto200(t *testing.T) {
	sink := &boundarySink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SelectedRoute(r, "/api/v1/repos")
		cancel()
		ResponseReady(r.Context(), 200)
	}), func() telemetry.SpanSink { return sink })
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/repos", nil).WithContext(ctx))
	if spans := sink.snapshot(); len(spans) != 1 || spans[0].Status != "cancelled" || spans[0].Attributes["http.response.status_code"] != 499 {
		t.Fatal("cancelled establishment fabricated success", spans)
	}
	ResponseReady(context.Background(), 200)
}
