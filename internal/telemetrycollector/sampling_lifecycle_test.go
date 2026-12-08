package telemetrycollector

import (
	"context"
	"os"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	usageSampler "otto/internal/usage/sampler"
	"testing"
	"time"
)

type resourceIdentityFixture struct {
	basics map[processidentity.PID]processidentity.Basic
}

func (f *resourceIdentityFixture) InspectBasic(_ context.Context, p processidentity.PID) (*processidentity.Basic, error) {
	v, ok := f.basics[p]
	if !ok {
		return nil, nil
	}
	return &v, nil
}
func TestSourceSamplePublicationRejectsRevokedRevision(t *testing.T) {
	for _, reenable := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "reenabled"}[reenable], func(t *testing.T) {
			s := coreService(t)
			cfg := s.Config()
			cfg.Enabled = true
			if err := s.Configure(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}
			uid := uint32(os.Getuid())
			exe := "/private/owned/daemon"
			id := processidentity.Basic{PID: processidentity.PID(os.Getpid()), RealUID: &uid, Executable: &exe, Birth: processidentity.Birth{Seconds: 1}}
			raw := &rawResourceFixture{snapshots: map[processidentity.PID]usageSampler.ProcessResourceSnapshot{id.PID: {Identity: id, Process: usageSampler.Process{Present: true, ResidentBytes: 1048576}}}}
			s.sampler = newResourceSampler(raw)
			s.sampler.identity = &resourceIdentityFixture{map[processidentity.PID]processidentity.Basic{id.PID: id}}
			arrived, resume := make(chan struct{}), make(chan struct{})
			s.samplePublish = &samplePublishBarrier{arrived, resume}
			done := make(chan error, 1)
			go func() { done <- s.sampleResources(context.Background()) }()
			<-arrived
			cfg.Enabled = false
			if err := s.Configure(context.Background(), cfg); err != nil {
				close(resume)
				t.Fatal(err)
			}
			if reenable {
				cfg.Enabled = true
				if err := s.Configure(context.Background(), cfg); err != nil {
					close(resume)
					t.Fatal(err)
				}
			}
			close(resume)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if got := s.Status().BufferedSamples; got != 0 {
				t.Fatal("revoked sample refilled buffer", got)
			}
			if reenable {
				if err := s.sampleResources(context.Background()); err != nil {
					t.Fatal(err)
				}
				if got := s.Status().BufferedSamples; got == 0 {
					t.Fatal("new consent cannot sample")
				}
			}
		})
	}
}

// Preserve the source's complete two-period worker test with an actual export
// serialization lock and injected raw counters; no collector or native reader
// is installed in this private fixture.
func TestSourceResourceSamplingContinuesWhileExportWorkerBlocked(t *testing.T) {
	s := coreService(t)
	clock := newControlledWorkerClock()
	s.workerClock = clock
	parked, exportLock := make(chan struct{}, 8), make(chan struct{})
	s.workerBarriers = &workerBarriers{samplingParked: parked, exportLockEntered: exportLock}
	uid := uint32(os.Getuid())
	exe := "/private/owned/daemon"
	id := processidentity.Basic{PID: processidentity.PID(os.Getpid()), RealUID: &uid, Executable: &exe, Birth: processidentity.Birth{Seconds: 1}}
	raw := &rawResourceFixture{snapshots: map[processidentity.PID]usageSampler.ProcessResourceSnapshot{id.PID: {Identity: id, Process: usageSampler.Process{Present: true, ResidentBytes: 1048576}}}}
	observed := &observedResourceFixture{rawResourceFixture: raw}
	s.sampler = newResourceSampler(observed)
	s.sampler.identity = &resourceIdentityFixture{map[processidentity.PID]processidentity.Basic{id.PID: id}}
	s.flushMu.Lock()
	locked := true
	defer func() {
		if locked {
			s.flushMu.Unlock()
		}
	}()
	s.launchSamplingWorker()
	awaitWorkerReceipt(t, parked, "initial disabled sampling park")
	cfg := s.Config()
	cfg.Enabled = true
	cfg.SampleIntervalSecs = 2
	if err := s.Configure(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	clock.nextTimer(t) // Initial sample is published before the real loop waits.
	s.mu.Lock()
	first := clonePointer(s.lastSample)
	s.mu.Unlock()
	if first == nil {
		t.Fatal("initial sample did not run")
	}
	if got := observed.reads.Load(); got != 1 {
		t.Fatal("initial raw sample count", got)
	}
	if got := s.Status().BufferedSamples; got == 0 {
		t.Fatal("initial raw sample was not published")
	}
	s.launchExportWorker()
	awaitWorkerReceipt(t, exportLock, "export serialization lock")
	// Both production loops are active. The actual export call has reached its
	// held lock; sampling must still honor its full two-second due boundary.
	clock.advance(time.Second)
	clock.nextTimer(t)
	s.mu.Lock()
	early := clonePointer(s.lastSample)
	s.mu.Unlock()
	if early == nil || !early.Equal(*first) || observed.reads.Load() != 1 {
		t.Fatal("sample ran before its configured two-second interval")
	}
	for period := 1; period <= 2; period++ {
		if period == 1 {
			clock.advance(time.Second)
		} else {
			clock.advance(time.Second)
			clock.nextTimer(t)
			if got := observed.reads.Load(); got != 2 {
				t.Fatal("sample ran before second full interval", got)
			}
			clock.advance(time.Second)
		}
		clock.nextTimer(t) // Completion barrier: sample and publication precede this timer.
		s.mu.Lock()
		sampled := clonePointer(s.lastSample)
		s.mu.Unlock()
		if sampled == nil || !sampled.Equal(first.Add(time.Duration(period)*2*time.Second)) {
			t.Fatal("sample did not advance by the full configured interval", period, sampled)
		}
		if got := observed.reads.Load(); got != int32(period+1) {
			t.Fatal("raw counters were not sampled each full period", period, got)
		}
	}

	s.mu.Lock()
	subsequent := clonePointer(s.lastSample)
	s.mu.Unlock()
	if err := s.Configure(context.Background(), telemetry.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	awaitWorkerReceipt(t, parked, "disabled sampling park")
	for period := 0; period < 2; period++ {
		clock.advance(2 * time.Second)
		s.mu.Lock()
		s.notifyLocked() // The real parked worker rechecks unchanged disabled consent.
		s.mu.Unlock()
		awaitWorkerReceipt(t, parked, "disabled sampling period")
	}
	if got := observed.reads.Load(); got != 3 {
		t.Fatal("raw sampling continued with consent disabled", got)
	}
	s.flushMu.Unlock()
	locked = false
	s.mu.Lock()
	stopped := s.lastSample == nil
	empty := len(s.points.points) == 0
	s.mu.Unlock()
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !s.ShutdownComplete() {
		t.Fatal("Close returned before worker owners joined")
	}
	if !stopped {
		t.Fatal("sampling continued after disabling collection")
	}
	if subsequent == nil || !subsequent.After(*first) {
		t.Fatal("sampling stopped behind export worker")
	}
	if !empty {
		t.Fatal("disable did not clear samples")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastSample != nil {
		t.Fatal("shutdown retained sample reservation")
	}
}
