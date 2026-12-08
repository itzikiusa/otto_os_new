package telemetrycollector

import (
	"context"
	"os"
	"otto/internal/processidentity"
	"time"
)

type samplePublishBarrier struct {
	arrived chan struct{}
	resume  chan struct{}
}

func (s *Service) launchSamplingWorker() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.sampler == nil {
		return
	}
	s.jobs.Add(1)
	go s.runSampling()
}
func (s *Service) runSampling() {
	defer s.endJob()
	for {
		s.mu.Lock()
		enabled, closed := s.config.Enabled, s.closed
		s.mu.Unlock()
		if closed {
			return
		}
		if enabled {
			_ = s.sampleResources(s.stopContext)
		}
		if !enabled {
			s.workerBarriers.noteSamplingParked()
			select {
			case <-s.stopContext.Done():
				return
			case <-s.samplingChanged:
			}
			continue
		}
		timer := s.workerClock.NewTimer(time.Second)
		select {
		case <-s.stopContext.Done():
			timer.Stop()
			return
		case <-s.samplingChanged:
			timer.Stop()
		case <-timer.C():
		}
	}
}
func (s *Service) sampleResources(ctx context.Context) error {
	s.profileLaunch.Lock()
	s.mu.Lock()
	if s.closed || !s.config.Enabled || s.sampler == nil {
		s.mu.Unlock()
		s.profileLaunch.Unlock()
		return nil
	}
	cfg, revision, sampler := s.config, s.revision, s.sampler
	desktop := s.desktop
	now := s.workerClock.Now()
	if s.lastSample != nil && now.Sub(*s.lastSample) < time.Duration(cfg.SampleIntervalSecs)*time.Second {
		s.mu.Unlock()
		s.profileLaunch.Unlock()
		return nil
	}
	s.lastSample = &now
	s.mu.Unlock()
	s.profileLaunch.Unlock()
	targets := []resourceTarget{}
	add := func(label string, pid processidentity.PID, birth *processidentity.Birth) {
		if sampler.identity == nil {
			return
		}
		basic, err := sampler.identity.InspectBasic(ctx, pid)
		if err != nil || basic == nil || basic.PID != pid || basic.Zombie || basic.RealUID == nil || *basic.RealUID != uint32(os.Getuid()) || basic.Executable == nil || (birth != nil && basic.Birth != *birth) {
			return
		}
		targets = append(targets, resourceTarget{label, *basic})
	}
	add("daemon", processidentity.PID(os.Getpid()), nil)
	if child := s.engine.ClickHouse(); child != nil {
		if pid := child.PID(); pid != nil && *pid > 0 {
			add("clickhouse", processidentity.PID(*pid), nil)
		}
	}
	var collector *OwnedChildIdentity
	if s.managed != nil {
		collector = s.managed.Registration().Snapshot()
		if collector != nil {
			add("collector", collector.PID, &collector.Birth)
		}
	}
	var desktopContext context.Context
	if desktop != nil {
		ownedContext, release, admissionErr := desktop.beginSample(ctx)
		if admissionErr == nil {
			defer release()
			desktopContext = ownedContext
			if owned, e := desktop.discover(ownedContext); e == nil {
				targets = append(targets, owned...)
			} else if ctx.Err() != nil {
				return ctx.Err()
			}
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	targets = deduplicateResourceTargets(targets)
	// Only selected owned incarnations are read. No process argv, native sampling
	// subprocess, engine wake or unowned WebKit discovery occurs in this worker.
	points, err := sampler.sampleTargetsWithDesktopContext(ctx, targets, now, desktopContext)
	if err != nil {
		return err
	}
	s.mu.Lock()
	hook := s.samplePublish
	s.samplePublish = nil
	s.mu.Unlock()
	if hook != nil {
		close(hook.arrived)
		<-hook.resume
	}
	s.profileLaunch.Lock()
	defer s.profileLaunch.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.config.Enabled || s.revision != revision {
		return nil
	}
	var current *OwnedChildIdentity
	if s.managed != nil {
		current = s.managed.Registration().Snapshot()
	}
	for _, point := range points {
		if desktopResourceLabel(point.Process) && (s.desktop != desktop || !desktop.valid()) {
			continue
		}
		if point.Process == "collector" && !sameCollectorIdentity(collector, current) {
			continue
		}
		before := s.points.dropped
		s.points.merge(point)
		s.dropped += s.points.dropped - before
		if s.spikes.observe(point, cfg) {
			if len(s.logs) >= logLimit {
				s.logs = s.logs[1:]
				s.dropped++
			}
			s.logs = append(s.logs, otlpSpike(point))
		}
	}
	return nil
}
func sameCollectorIdentity(a, b *OwnedChildIdentity) bool { return a != nil && b != nil && *a == *b }
