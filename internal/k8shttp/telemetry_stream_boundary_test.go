package k8shttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/k8s"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type streamBoundarySink struct {
	mu    sync.Mutex
	spans []telemetry.SpanRecord
}

func (*streamBoundarySink) Enabled() bool { return true }
func (s *streamBoundarySink) Record(v telemetry.SpanRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, v)
}
func (s *streamBoundarySink) snapshot() []telemetry.SpanRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]telemetry.SpanRecord(nil), s.spans...)
}

type streamBoundaryWriter struct {
	*httptest.ResponseRecorder
	once    sync.Once
	flushed chan struct{}
}

func (w *streamBoundaryWriter) Flush() {
	w.ResponseRecorder.Flush()
	w.once.Do(func() { close(w.flushed) })
}
func TestActualFollowHTTPSpanFinishesBeforeHeldBodyAndStays200(t *testing.T) {
	f := registry(t, fixtureExecutor(func(context.Context, k8s.Invocation) (k8s.CLIOutput, error) { return k8s.CLIOutput{Stdout: `{}`}, nil }))
	created := f.req("POST", "clusters", `{"name":"boundary","context_name":"ctx"}`)
	if created.Code != 201 {
		t.Fatal(created.Code, created.Body.String())
	}
	var cluster k8s.Cluster
	if err := json.Unmarshal(created.Body.Bytes(), &cluster); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(f.srv.DataDir(), "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	// Same actual owned LogRunner subprocess protocol as the existing log test.
	// The body remains genuinely open until request cancellation joins its owner.
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte("#!/bin/sh\nprintf 'held log\n'\nexec /bin/sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	h, err := NewLogs(LogsOptions{RegistryOptions: RegistryOptions{Options: Options{Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(f.store, func(*http.Request, auth.Context, string) error { return f.guardErr })}, Store: f.store, Clusters: f.srv}, Runner: k8s.LogRunner{Environment: []string{}}})
	if err != nil {
		t.Fatal(err)
	}
	sink := &streamBoundarySink{}
	wrapped := telemetryrequest.Wrap(h, func() telemetry.SpanSink { return sink })
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest("GET", "/api/v1/k8s/clusters/"+cluster.ID+"/pods/shop/web/logs?follow=true", nil).WithContext(ctx)
	w := &streamBoundaryWriter{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{})}
	done := make(chan struct{})
	go func() { defer close(done); wrapped.ServeHTTP(w, request) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("original Follow owner did not join after cancellation")
		}
	}()
	select {
	case <-w.flushed:
	case <-time.After(5 * time.Second):
		t.Fatal("real Follow did not establish/flush first body bytes")
	}
	select {
	case <-done:
		t.Fatal("fixture did not retain real open body")
	default:
	}
	spans := sink.snapshot()
	if len(spans) != 1 || spans[0].Kind != "server" || spans[0].Status != "ok" || spans[0].Attributes["http.response.status_code"] != 200 {
		t.Errorf("constructed original streaming response must already have exactly one200 server span while body is open: %+v", spans)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("original Follow owner did not join")
	}
	final := sink.snapshot()
	if len(final) != 1 || final[0].Status != "ok" || final[0].Attributes["http.response.status_code"] != 200 {
		t.Errorf("later body cancellation replaced/duplicated established200 span: %+v", final)
	}
	if w.Code != 200 || w.Body.String() != "held log\n" {
		t.Fatal("HTTP body/status changed", w.Code, w.Body.String())
	}
}
