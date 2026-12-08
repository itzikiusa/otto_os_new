package handover

import (
	"context"
	"otto/internal/sessionmodel"
	"testing"
	"time"
)

func TestSourceWorkerPanicReleasesClaimAndRetainsDeliveryForRetry(t *testing.T) {
	s, m, u := fixture(t, nil)
	entered := make(chan struct{})
	s.options.Gather = func(context.Context, sessionmodel.Session) (string, error) {
		close(entered)
		panic("owned summary fixture panic")
	}
	if _, e := s.Begin(context.Background(), u, "source", Request{Target: Target{Kind: "existing_session", SessionID: "target"}}); e != nil {
		t.Fatal(e)
	}
	<-entered
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("panicked worker not joined")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.submits) != 0 {
		t.Fatal("panicked worker injected")
	}
	d, e := parseDelivery(m.rows["target"], "missing")
	if e != nil || d.State != "preparing" {
		t.Fatal(d, e)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.claims) != 0 {
		t.Fatal("claim retained after worker panic")
	}
}
