package telemetrycollector

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/telemetry"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPrivateOTLPPeerAcceptanceIsNotConfirmedExport(t *testing.T) {
	s := coreService(t)
	c := s.Config()
	c.Enabled = true
	if err := s.Configure(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	span := telemetry.NewSpanRecord("op", "server", 1)
	span.Status = "error"
	if !s.TryRecord(span) {
		t.Fatal("not queued")
	}
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || !strings.HasPrefix(r.URL.Path, "/v1/") {
			t.Error(r.Method, r.URL.Path)
		}
		w.Write([]byte("{}"))
	}))
	defer peer.Close()
	accepted, err := s.exportBuffered(context.Background(), peer.URL)
	if err != nil || accepted != 1 {
		t.Fatal(accepted, err)
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	if s.Status().Exported != 0 || s.Status().Queued != 0 || s.Status().CollectorReady {
		t.Fatal("acceptance falsely certified", s.Status())
	}
}
func TestPrivateOTLPPeerRetriesPartialRejectionAndRequeues(t *testing.T) {
	s := coreService(t)
	c := s.Config()
	c.Enabled = true
	s.Configure(context.Background(), c)
	s.TryRecord(telemetry.NewSpanRecord("op", "server", 1))
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Write([]byte(`{"partialSuccess":{"rejectedSpans":"1"}}`))
	}))
	defer peer.Close()
	accepted, err := s.exportBuffered(context.Background(), peer.URL)
	if err == nil || !strings.Contains(err.Error(), "collector rejected telemetry records") || accepted != 0 || calls.Load() != 3 {
		t.Fatal(accepted, err, calls.Load())
	}
	if s.Status().Queued != 1 || s.Status().Dropped != 0 {
		t.Fatal(s.Status())
	}
}
func TestSourceCanceledPendingExportIsAccountedWithoutClaimingAcceptance(t *testing.T) {
	s := coreService(t)
	c := s.Config()
	c.Enabled = true
	s.Configure(context.Background(), c)
	for range 17 {
		s.TryRecord(telemetry.NewSpanRecord("op", "server", 1))
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer peer.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := s.exportBuffered(ctx, peer.URL); done <- err }()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if s.Status().Dropped != 17 {
		t.Fatal(s.Status())
	}
	// A completed acknowledged batch must not be charged by pending cleanup.
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) }))
	defer good.Close()
	for range 8 {
		s.TryRecord(telemetry.NewSpanRecord("op", "server", 1))
	}
	if _, err := s.exportBuffered(context.Background(), good.URL); err != nil {
		t.Fatal(err)
	}
	if s.Status().Dropped != 17 {
		t.Fatal(s.Status())
	}
}
func TestSourceCancelledExportRequeuesUnsentPoints(t *testing.T) {
	s := coreService(t)
	c := s.Config()
	c.Enabled = true
	s.Configure(context.Background(), c)
	for _, ts := range []int64{60, 120, 180} {
		n := 1.0
		s.publishPoint(s.Revision(), telemetry.ResourcePoint{Timestamp: ts, Process: "daemon", CPUPercent: &n})
	}
	ctx, cancel := context.WithCancel(context.Background())
	entered, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		pending := s.takePoints()
		defer pending.finish()
		pending.sent = 1
		close(entered)
		<-ctx.Done()
	}()
	<-entered
	cancel()
	<-done
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := s.points.keys()
	if len(keys) != 2 || keys[0].minute != 120 || keys[1].minute != 180 {
		t.Fatal(keys)
	}
	if s.dropped != 0 {
		t.Fatal(s.dropped)
	}
}
func TestConsentChangeCancelsRealOwnedTransportAndCloseJoins(t *testing.T) {
	for _, closeService := range []bool{false, true} {
		t.Run(map[bool]string{false: "optout", true: "close"}[closeService], func(t *testing.T) {
			s := coreService(t)
			c := s.Config()
			c.Enabled = true
			if err := s.Configure(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			s.TryRecord(telemetry.NewSpanRecord("op", "server", 1))
			entered, release := make(chan struct{}), make(chan struct{})
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				select {
				case <-r.Context().Done():
				case <-release:
				}
			}))
			defer peer.Close()
			defer close(release)
			done := make(chan error, 1)
			go func() { _, err := s.exportBuffered(context.Background(), peer.URL); done <- err }()
			<-entered
			if closeService {
				if err := s.Close(context.Background()); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := s.Configure(context.Background(), telemetry.DefaultConfig()); err != nil {
					t.Fatal(err)
				}
			}
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if s.Status().Queued != 0 || s.Status().Exported != 0 || s.Status().Dropped != 1 || s.Status().CollectorReady {
				t.Fatal(s.Status())
			}
		})
	}
}
func TestCloseClearsRequeuedPendingPointsAfterJoiningTransport(t *testing.T) {
	s := coreService(t)
	c := s.Config()
	c.Enabled = true
	if err := s.Configure(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	cpu := 1.0
	s.publishPoint(s.Revision(), telemetry.ResourcePoint{Timestamp: 60, Process: "daemon", CPUPercent: &cpu})
	entered, release := make(chan struct{}), make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-release }))
	defer peer.Close()
	defer close(release)
	done := make(chan error, 1)
	go func() { _, err := s.exportBuffered(context.Background(), peer.URL); done <- err }()
	<-entered
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if s.Status().BufferedSamples != 0 {
		t.Fatal("close cleared before pending cleanup finished", s.Status())
	}
}
