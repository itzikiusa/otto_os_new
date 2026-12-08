package telemetrycollector

import (
	"context"
	"otto/internal/telemetry"
	"testing"
)

// This barrier reproduces pending metrics cleanup arriving after Configure's
// clear, including reenable. The source ordering is intentionally corrected;
// cancellation without consent revocation must retain unsent points.
func TestDelayedPendingPointsRespectConsentEpoch(t *testing.T) {
	for _, mode := range []string{"disabled", "reenabled", "enabled-config-change"} {
		t.Run(mode, func(t *testing.T) {
			s := coreService(t)
			cfg := s.Config()
			cfg.Enabled = true
			if err := s.Configure(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}
			cpu := 5.0
			if !s.publishPoint(s.Revision(), telemetry.ResourcePoint{Timestamp: 120, Process: "daemon", CPUPercent: &cpu}) {
				t.Fatal("point refused")
			}
			pending := s.takePoints()
			release, done := make(chan struct{}), make(chan struct{})
			go func() { <-release; pending.finish(); close(done) }()
			if mode == "enabled-config-change" {
				cfg.TracesDays = 2
			} else {
				cfg.Enabled = false
			}
			if err := s.Configure(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}
			if mode == "reenabled" {
				cfg.Enabled = true
				if err := s.Configure(context.Background(), cfg); err != nil {
					t.Fatal(err)
				}
			}
			close(release)
			<-done
			want := uint64(0)
			if mode == "enabled-config-change" {
				want = 1
			}
			if got := s.Status().BufferedSamples; got != want {
				t.Fatalf("delayed cleanup buffered=%d want=%d", got, want)
			}
		})
	}
}
