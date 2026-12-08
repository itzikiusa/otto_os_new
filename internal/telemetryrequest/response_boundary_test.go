package telemetryrequest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/telemetry"
	"sync"
	"testing"
)

type boundarySink struct {
	mu    sync.Mutex
	spans []telemetry.SpanRecord
}

func (*boundarySink) Enabled() bool { return true }
func (s *boundarySink) Record(v telemetry.SpanRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, v)
}
func (s *boundarySink) snapshot() []telemetry.SpanRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]telemetry.SpanRecord(nil), s.spans...)
}
func TestOrdinaryJSONDoesNotFinishAtFirstHeader(t *testing.T) {
	sink := &boundarySink{}
	headers := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SelectedRoute(r, "/api/v1/repos")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		close(headers)
		<-release
		_, _ = w.Write([]byte(`{"actual":"complete"}`))
	}), func() telemetry.SpanSink { return sink })
	w := httptest.NewRecorder()
	go func() { defer close(done); h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/repos", nil)) }()
	<-headers
	if spans := sink.snapshot(); len(spans) != 0 {
		t.Errorf("ordinary JSON finalized merely on headers: %+v", spans)
	}
	close(release)
	<-done
	if spans := sink.snapshot(); len(spans) != 1 || spans[0].Status != "ok" || spans[0].Attributes["http.response.status_code"] != 200 {
		t.Fatal("ordinary JSON completion changed", spans)
	}
	if w.Body.String() != `{"actual":"complete"}` {
		t.Fatal("ordinary body changed")
	}
}
func TestCancellationBeforeResponseEstablishmentStill499(t *testing.T) {
	sink := &boundarySink{}
	entered := make(chan struct{})
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SelectedRoute(r, "/api/v1/k8s/clusters/{id}/logs")
		close(entered)
		<-r.Context().Done()
	}), func() telemetry.SpanSink { return sink })
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/k8s/clusters/private/logs", nil).WithContext(ctx))
	}()
	<-entered
	cancel()
	<-done
	if spans := sink.snapshot(); len(spans) != 1 || spans[0].Status != "cancelled" || spans[0].Attributes["http.response.status_code"] != 499 {
		t.Fatal("pre-establishment cancellation changed", spans)
	}
}
