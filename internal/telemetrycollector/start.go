package telemetrycollector

import (
	"context"
	"errors"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	"otto/internal/usage"
	usageSampler "otto/internal/usage/sampler"
	"time"
)

// Start owns managed recovery and persisted service state; it borrows engine.
// If cancellation leaves accepted startup work cleaning up, it returns BOTH a
// nonnil owner and an error. Every caller must Close that owner before releasing
// the borrowed usage engine, including when Close must be retried after timeout.
// The managed constructor attaches a genuine readonly native sampler. Embedded
// UI attribution remains absent until an actual Wails-owned cohort is supplied.
func Start(ctx context.Context, engine *usage.Engine, dataDir string, c telemetry.Config) (*Service, error) {
	if engine == nil {
		return nil, errors.New("telemetry requires usage engine")
	}
	inspector, err := processidentity.NewInspector()
	if err != nil {
		return nil, err
	}
	return StartWithHost(ctx, engine, dataDir, c, HostResources{Inspector: inspector, Mode: HostModeHeadless})
}

// HostResources borrows one concrete identity inspector for actual collector
// ownership and raw resource snapshots. Headless explicitly selects source
// development UI absence. A Wails-owned receipt/cohort adapter remains separate;
// absence of such a receipt can never be claimed as measured UI resources.
type HostMode string

const (
	HostModeHeadless      HostMode = "headless"
	HostModeNativePending HostMode = "native-pending"
)

type HostResources struct {
	Mode      HostMode
	Inspector *processidentity.Inspector
	Headless  bool
}

func StartWithHost(ctx context.Context, engine *usage.Engine, dataDir string, c telemetry.Config, host HostResources) (*Service, error) {
	if engine == nil {
		return nil, errors.New("telemetry requires usage engine")
	}
	if host.Inspector == nil {
		return nil, errors.New("telemetry requires actual process identity inspector")
	}
	if host.Headless && host.Mode != "" && host.Mode != HostModeHeadless {
		return nil, errors.New("conflicting telemetry host mode")
	}
	if host.Mode == "" && host.Headless {
		host.Mode = HostModeHeadless
	}
	if host.Mode != HostModeHeadless && host.Mode != HostModeNativePending {
		return nil, errors.New("telemetry requires explicit headless or native-pending host mode")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := usageSampler.NewProcessResources(host.Inspector)
	if err != nil {
		return nil, err
	}
	runtime, err := NewManagedRuntime(host.Inspector)
	if err != nil {
		return nil, err
	}
	sampler := newResourceSampler(raw)
	sampler.identity = host.Inspector
	return startWithRuntimeMode(ctx, engine, dataDir, c, runtime, host.Mode, sampler)
}

// The private concrete runtime seam permits injected process identity readers
// in owned-file tests; no generic health/success/process callbacks are exposed.
func startWithRuntime(ctx context.Context, engine *usage.Engine, dataDir string, c telemetry.Config, runtime *ManagedRuntime, samplers ...*resourceSampler) (*Service, error) {
	return startWithRuntimeMode(ctx, engine, dataDir, c, runtime, HostModeHeadless, samplers...)
}
func startWithRuntimeMode(ctx context.Context, engine *usage.Engine, dataDir string, c telemetry.Config, runtime *ManagedRuntime, mode HostMode, samplers ...*resourceSampler) (*Service, error) {
	if c.Validate() != nil {
		c = telemetry.DefaultConfig()
	}
	s, err := New(engine, dataDir, c)
	if err != nil {
		runtime.Close(context.Background())
		return nil, err
	}
	if len(samplers) > 0 {
		s.sampler = samplers[0]
	}
	s.hostMode = mode
	s.managedMode = true
	s.managed = runtime
	s.jobs.Add(1)
	result := make(chan struct{})
	epoch := s.epoch
	go func() {
		defer s.jobs.Done()
		defer close(result)
		owned, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(epoch, cancel)
		defer stop()
		recoveryErr := runtime.RecoverOwned(owned, s.dir)
		s.mu.Lock()
		if s.closed || owned.Err() != nil {
			s.mu.Unlock()
			return
		}
		s.orphansRecovered = recoveryErr == nil
		if recoveryErr != nil {
			s.lastError = stringPointer("Could not recover managed telemetry collector: another owner is active or ownership could not be verified")
		}
		s.mu.Unlock()
		persisted := loadPersisted(s.dir)
		s.mu.Lock()
		if s.closed || owned.Err() != nil {
			s.mu.Unlock()
			return
		}
		s.persisted = persisted
		enabled := s.config.Enabled
		if enabled && s.persisted.ScheduleStartedAt == nil {
			now := time.Now().Unix()
			s.persisted.ScheduleStartedAt = &now
		}
		s.mu.Unlock()
		if enabled {
			s.analysisMu.Lock()
			err := s.savePersisted()
			s.analysisMu.Unlock()
			if err != nil {
				s.mu.Lock()
				s.lastError = stringPointer("Could not persist telemetry analysis schedule")
				s.mu.Unlock()
			}
		}
		if owned.Err() == nil {
			s.launchExportWorker()
			s.launchSamplingWorker()
		}
	}()
	select {
	case <-ctx.Done():
		return s, ctx.Err()
	case <-result:
		if err := ctx.Err(); err != nil {
			return s, err
		}
		return s, nil
	}
}
func stringPointer(v string) *string { return &v }
func clonePointer[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
