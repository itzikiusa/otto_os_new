//go:build darwin

package telemetrycollector

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestProfileGatesNeverInvokeNativeCapture(t *testing.T) {
	s := coreService(t)
	if _, err := s.Profile(context.Background()); err == nil || err.Error() != "enable telemetry and native profiling first" {
		t.Fatal(err)
	}
	if !s.profileMu.TryLock() {
		t.Fatal("profile lock unavailable")
	}
	if _, err := s.Profile(context.Background()); err == nil || err.Error() != "a native profile is already running" {
		t.Fatal(err)
	}
	s.profileMu.Unlock()
	cfg := s.Config()
	cfg.Enabled = true
	cfg.NativeProfiling = true
	if err := s.Configure(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	s.profileMu.Lock()
	s.lastProfile = time.Now().Unix()
	s.profileMu.Unlock()
	if _, err := s.Profile(context.Background()); err == nil || err.Error() != "wait 60 seconds between profiles" {
		t.Fatal(err)
	}
	s.profileMu.Lock()
	s.lastProfile = 0
	s.profileMu.Unlock()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Profile(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestSourceOptOutDuringProfileSetupCannotLaunchSample(t *testing.T) {
	s := coreService(t)
	cfg := s.Config()
	cfg.Enabled = true
	cfg.NativeProfiling = true
	if err := s.Configure(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	arrived, resume := make(chan struct{}), make(chan struct{})
	s.profileSetup = &profileSetupBarrier{arrived: arrived, resume: resume}
	out := make(chan error, 1)
	go func() { _, err := s.Profile(context.Background()); out <- err }()
	<-arrived
	cfg.Enabled = false
	if err := s.Configure(context.Background(), cfg); err != nil {
		close(resume)
		t.Fatal(err)
	}
	close(resume)
	if err := <-out; err == nil || err.Error() != "profiling was disabled during setup" {
		t.Fatal(err)
	}
	if s.LatestProfile() != nil {
		t.Fatal("revoked profile saved")
	}
}
