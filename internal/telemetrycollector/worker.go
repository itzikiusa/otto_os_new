package telemetrycollector

import (
	"context"
	"errors"
	"os"
	"otto/internal/telemetry"
	"otto/internal/usage"
	"time"
)

const flushErrorMessage = "Local telemetry export failed; buffered data is kept and retried automatically. Check the embedded ClickHouse engine and telemetry/collector.log."

type retainedFlush struct {
	collector *Collector
	lease     *usage.Lease
	err       error
}

func (s *Service) RequestFlush() {
	s.mu.Lock()
	if !s.closed {
		s.flushRequested = true
	}
	s.mu.Unlock()
}
func (s *Service) notifyLocked() {
	select {
	case s.samplingChanged <- struct{}{}:
	default:
	}
	select {
	case s.changed <- struct{}{}:
	default:
	}
}
func (s *Service) launchExportWorker() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.jobs.Add(1)
	go s.runExport()
}
func (s *Service) runExport() {
	defer s.endJob()
	for {
		s.mu.Lock()
		enabled, closed, epoch := s.config.Enabled, s.closed, s.epoch
		s.mu.Unlock()
		if closed {
			return
		}
		if !enabled {
			select {
			case <-s.stopContext.Done():
				return
			case <-s.changed:
			}
			continue
		}
		if err := s.tick(epoch); err != nil && epoch.Err() == nil {
			s.mu.Lock()
			if !s.closed && s.config.Enabled && s.epoch == epoch {
				s.lastError = stringPointer(flushErrorMessage)
				s.ready = false
				n := time.Now().Add(60 * time.Second)
				s.nextStart = &n
			}
			s.mu.Unlock()
		}
		timer := s.workerClock.NewTimer(time.Second)
		select {
		case <-s.stopContext.Done():
			timer.Stop()
			return
		case <-s.changed:
			timer.Stop()
		case <-timer.C():
		}
	}
}
func (s *Service) tick(ctx context.Context) error {
	s.mu.Lock()
	if s.closed || !s.config.Enabled {
		s.mu.Unlock()
		return nil
	}
	cfg := s.config
	var since *time.Duration
	if s.lastFlush != nil {
		v := time.Since(*s.lastFlush)
		since = &v
	}
	due, wake := flushDecision(len(s.queue) > 0 || len(s.points.points) > 0 || len(s.logs) > 0, s.flushRequested, since, len(s.queue))
	backoff := s.nextStart != nil && s.nextStart.After(time.Now())
	s.mu.Unlock()
	if due && !backoff {
		if err := s.flush(ctx, cfg, wake); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	analyze := time.Now().Unix() >= s.nextAnalysisAt(cfg, time.Now().Unix()) && (s.analysisRetry == nil || !s.analysisRetry.After(time.Now()))
	s.mu.Unlock()
	if analyze {
		if _, err := s.Analyze(ctx); err != nil && ctx.Err() == nil {
			s.mu.Lock()
			if !s.closed && s.config.Enabled {
				retry := time.Now().Add(15 * time.Minute)
				s.analysisRetry = &retry
				s.lastError = stringPointer("Scheduled telemetry analysis failed; retrying later.")
			}
			s.mu.Unlock()
		}
	}
	return nil
}
func (s *Service) capturedCurrent(c *usage.ClickHouse, revision uint64) bool {
	s.mu.Lock()
	valid := !s.closed && s.config.Enabled && s.revision == revision
	s.mu.Unlock()
	if !valid || c == nil || s.engine.ClickHouse() != c {
		return false
	}
	if c.ServerAlive() {
		return true
	}
	// Retirement can be observed inside drain after rows were accepted, before
	// the next flush's source getter runs. Ask that same Engine getter to heal
	// now; otherwise this rejection incurs one60s backoff just to discover the
	// dead object and a second60s backoff before using its replacement. Never
	// borrow/query a different object here or publish this stale settlement.
	s.mu.Lock()
	request := !s.closed && s.config.Enabled && s.revision == revision && s.retirementHeal != c
	if request {
		s.retirementHeal = c
	}
	s.mu.Unlock()
	if request {
		_, _ = s.engine.TelemetryClickHouse()
	}
	return false
}
func (s *Service) ensureCapturedSchema(ctx context.Context, c *usage.ClickHouse, revision uint64, cfg telemetry.Config) error {
	if !s.capturedCurrent(c, revision) {
		return errors.New("telemetry captured engine or configuration retired")
	}
	s.mu.Lock()
	fresh := s.schemaEngine == c && s.schemaRevision == revision
	s.mu.Unlock()
	if fresh {
		return nil
	}
	for _, statement := range schemaStatements(cfg) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.capturedCurrent(c, revision) {
			return errors.New("telemetry captured engine or configuration retired")
		}
		if err := c.Exec(ctx, statement); err != nil {
			return err
		}
	}
	if !s.capturedCurrent(c, revision) {
		return errors.New("telemetry captured engine or configuration retired")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.revision != revision {
		return errors.New("telemetry configuration retired")
	}
	s.schemaEngine = c
	s.schemaRevision = revision
	return nil
}

// flush retains the exact captured usage object and lease until managed Stop
// confirms cleanup. A cleanup error retains both owners for Close, never release.
func (s *Service) flush(ctx context.Context, cfg telemetry.Config, mustWake bool) error {
	if !s.beginJob() {
		return errors.New("telemetry collector closed")
	}
	defer s.endJob()
	s.workerBarriers.noteExportLock()
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	if len(s.retained) > 0 {
		s.mu.Unlock()
		return errors.New("telemetry collector cleanup is still owned")
	}
	s.mu.Unlock()
	c, err := s.engine.TelemetryClickHouse()
	if err != nil {
		return err
	}
	lease := c.TryKeepAwakeBackground()
	if lease == nil && mustWake {
		lease, err = c.WakeBackground(ctx)
		if err != nil {
			return err
		}
	}
	if lease == nil {
		return nil
	}
	s.mu.Lock()
	revision := s.revision
	s.flushRequested = false
	managed := s.managed
	recover := !s.orphansRecovered
	s.mu.Unlock()
	if managed == nil {
		lease.Close()
		return errors.New("telemetry managed startup is not active")
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		lease.Close()
		return err
	}
	collector, err := managed.StartManaged(ctx, s.dir, lease.Endpoint, cfg, recover)
	if err != nil {
		if collector != nil {
			s.retainFlush(collector, lease, err)
		} else {
			lease.Close()
		}
		return err
	}
	s.mu.Lock()
	s.orphansRecovered = true
	s.mu.Unlock()
	var accepted uint64
	result := s.ensureCapturedSchema(ctx, c, revision, cfg)
	if result == nil {
		accepted, result = s.exportBuffered(ctx, collector.Endpoints().OTLP)
	}
	stats := s.drain(ctx, collector, c, revision, accepted)
	if err := collector.Stop(context.Background()); err != nil {
		s.retainFlush(collector, lease, err)
		return errors.Join(result, err)
	}
	lease.Close()
	if err := ctx.Err(); err != nil {
		return errors.Join(result, err)
	}
	if !s.capturedCurrent(c, revision) {
		return errors.Join(result, errors.New("telemetry captured engine or configuration retired"))
	}
	settled := settle(stats, accepted)
	s.mu.Lock()
	s.exported += settled.Exported
	s.collectorFailed += settled.Failed
	if result == nil && !s.closed && s.revision == revision {
		now := time.Now()
		wall := now.Unix()
		s.lastFlush = &now
		s.lastFlushAt = &wall
		s.ready = settled.Error == nil
		s.lastError = clonePointer(settled.Error)
	}
	s.mu.Unlock()
	return result
}
func (s *Service) retainFlush(c *Collector, l *usage.Lease, err error) {
	s.mu.Lock()
	s.retained = append(s.retained, retainedFlush{c, l, err})
	s.mu.Unlock()
}
func (s *Service) drain(ctx context.Context, collector *Collector, c *usage.ClickHouse, revision uint64, accepted uint64) *exporterStats {
	start := time.Now()
	var last *exporterStats
	for time.Since(start) < 25*time.Second && collector.Alive() {
		if ctx.Err() != nil || !s.capturedCurrent(c, revision) {
			break
		}
		if stats, err := collector.ExporterStats(ctx); err == nil && stats != nil {
			last = stats
		}
		if last != nil {
			s.mu.Lock()
			s.collectorQueue = last.QueueSize
			s.mu.Unlock()
			if drained(*last, accepted) && time.Since(start) >= 11*time.Second {
				break
			}
		}
		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return last
		case <-timer.C:
		}
	}
	return last
}
