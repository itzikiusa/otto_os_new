package telemetrycollector

import (
	"context"
	"testing"

	"otto/internal/telemetry"
)

func TestReviewRevokedSpanCannotRequeueAfterReenable(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		name := "enabled-only-change-preserves-unsent"
		if revoke {
			name = "disable-reenable-discards-unsent"
		}
		t.Run(name, func(t *testing.T) {
			s := coreService(t)
			cfg := s.Config()
			cfg.Enabled = true
			if err := s.Configure(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			oldEpoch := s.epoch
			originConsent := s.consentEpoch
			s.mu.Unlock()
			checked, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				// Reproduce the actual exportBuffered boundary: cancellation is
				// checked before requeue acquires the service mutex. This barrier
				// is synthetic; no HTTP/collector execution is claimed here.
				if oldEpoch.Err() == nil {
					close(checked)
					<-resume
					s.requeue([]queuedSpan{{span: telemetry.NewSpanRecord("before-consent-change", "server", 12)}}, originConsent)
				}
			}()
			<-checked
			if revoke {
				cfg.Enabled = false
				if err := s.Configure(context.Background(), cfg); err != nil {
					close(resume)
					<-done
					t.Fatal(err)
				}
			}
			cfg.Enabled = true
			if err := s.Configure(context.Background(), cfg); err != nil {
				close(resume)
				<-done
				t.Fatal(err)
			}
			close(resume)
			<-done
			want := uint64(1)
			if revoke {
				want = 0
			}
			if got := s.Status().Queued; got != want {
				t.Fatalf("requeued spans = %d, want %d after consent transition", got, want)
			}
		})
	}
}
