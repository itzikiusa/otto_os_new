package telemetrycollector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"otto/internal/telemetry"
	"otto/internal/usage"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// Service borrows the actual usage engine. This constructor admits only bounded
// in-memory collection; it never claims a collector process or export is ready.
// The later managed startup layer owns recovery/persistence and worker launch.
type Service struct {
	workerClock              workerClock
	workerBarriers           *workerBarriers
	hostMode                 HostMode
	desktop                  *DesktopRegistration
	sampler                  *resourceSampler
	samplingChanged          chan struct{}
	lastSample               *time.Time
	spikes                   *spikeDetector
	samplePublish            *samplePublishBarrier
	profileMu                sync.Mutex
	profileLaunch            sync.Mutex
	profileEpoch             context.Context
	cancelProfile            context.CancelFunc
	lastProfile              int64
	profileSetup             *profileSetupBarrier
	flushMu                  sync.Mutex
	changed                  chan struct{}
	stopContext              context.Context
	stopService              context.CancelFunc
	lastFlush                *time.Time
	flushRequested           bool
	nextStart, analysisRetry *time.Time
	schemaEngine             *usage.ClickHouse
	retirementHeal           *usage.ClickHouse
	schemaRevision           uint64
	retained                 []retainedFlush

	exportMu                        sync.Mutex
	workflowMetricWindow            workflowMetricWindow // guarded by exportMu
	redisMetricWindow               workflowMetricWindow // guarded by exportMu
	analysisMu                      sync.Mutex
	persisted                       persistedState
	managedMode                     bool
	managed                         *ManagedRuntime
	orphansRecovered                bool
	lastError                       *string
	ready                           bool
	lastFlushAt                     *int64
	collectorFailed, collectorQueue uint64
	closeErr                        error
	closeErrorReported              bool
	shutdownComplete                bool
	epoch                           context.Context
	cancelEpoch                     context.CancelFunc
	mu                              sync.Mutex
	engine                          *usage.Engine
	dir                             string
	config                          telemetry.Config
	revision                        uint64
	consentEpoch                    uint64
	queue                           []queuedSpan
	points                          *pointBuffer
	logs                            []any
	dropped, exported               uint64
	closed                          bool
	jobs                            sync.WaitGroup
	closeDone                       chan struct{}
}

var _ telemetry.SpanSink = (*Service)(nil)

func New(engine *usage.Engine, dataDir string, c telemetry.Config) (*Service, error) {
	if engine == nil {
		return nil, errors.New("telemetry requires usage engine")
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	epoch, cancelEpoch := context.WithCancel(context.Background())
	stopContext, stopService := context.WithCancel(context.Background())
	profileEpoch, cancelProfile := context.WithCancel(context.Background())
	return &Service{workerClock: realWorkerClock{}, samplingChanged: make(chan struct{}, 1), spikes: newSpikeDetector(), profileEpoch: profileEpoch, cancelProfile: cancelProfile, changed: make(chan struct{}, 1), stopContext: stopContext, stopService: stopService, epoch: epoch, cancelEpoch: cancelEpoch, engine: engine, dir: filepath.Join(dataDir, "telemetry"), config: c, revision: 1, points: newPointBuffer(), persisted: defaultPersisted()}, nil
}
func (s *Service) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.config.Enabled
}
func (s *Service) Config() telemetry.Config { s.mu.Lock(); defer s.mu.Unlock(); return s.config }
func (s *Service) Revision() uint64         { s.mu.Lock(); defer s.mu.Unlock(); return s.revision }
func (s *Service) Configure(ctx context.Context, c telemetry.Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.beginJob() {
		return errors.New("telemetry collector closed")
	}
	defer s.endJob()
	s.mu.Lock()
	managed, closed := s.managedMode, s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("telemetry collector closed")
	}
	if managed && c.Enabled {
		if err := s.ensureSchedule(); err != nil {
			return err
		}
	}
	s.profileLaunch.Lock()
	defer s.profileLaunch.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("telemetry collector closed")
	}
	if !c.Enabled || !c.NativeProfiling {
		s.cancelProfile()
		s.profileEpoch, s.cancelProfile = context.WithCancel(context.Background())
	}
	s.cancelEpoch()
	s.epoch, s.cancelEpoch = context.WithCancel(context.Background())
	s.config = c
	s.revision++
	s.notifyLocked()
	if !c.Enabled {
		s.consentEpoch++
		s.ready = false
		s.schemaEngine = nil
		s.nextStart = nil
		s.dropped += uint64(len(s.queue))
		s.queue = nil
		s.points = newPointBuffer()
		s.logs = nil
		s.lastSample = nil
		s.spikes = newSpikeDetector()
		if s.sampler != nil {
			s.sampler.reset()
		}
	}
	return nil
}
func (s *Service) Record(span telemetry.SpanRecord) { s.TryRecord(span) }
func (s *Service) TryRecord(span telemetry.SpanRecord) bool {
	return s.tryRecord(span, false)
}

// TryRecordUI receives spans after validation against the browser operation
// and component registry. That provenance is local to the bounded queue.
func (s *Service) TryRecordUI(span telemetry.SpanRecord) bool {
	pagePaint := span.Name == "ui.render" && span.Kind == "internal" && span.Status == "ok"
	return s.tryRecord(span, pagePaint)
}

type queuedSpan struct {
	span      telemetry.SpanRecord
	pagePaint bool
	operation measuredOperation
}

func (s *Service) tryRecord(span telemetry.SpanRecord, pagePaint bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.config.Enabled {
		return false
	}
	return s.recordLocked(queuedSpan{span: span, pagePaint: pagePaint})
}

// RecordDuringConsent binds completion to the current opt-in period.
func (s *Service) RecordDuringConsent() func(telemetry.SpanRecord) {
	return s.recordDuringConsent(false)
}

// RecordDeferredDuringConsent keeps deferred driver provenance distinct from
// ordinary trace ingestion and other consent-bound instrumentation.
func (s *Service) RecordDeferredDuringConsent() func(telemetry.SpanRecord) {
	return s.recordDuringConsent(true)
}

func (s *Service) recordDuringConsent(deferred bool) func(telemetry.SpanRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.config.Enabled {
		return nil
	}
	consent := s.consentEpoch
	return func(span telemetry.SpanRecord) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.closed && s.config.Enabled && s.consentEpoch == consent {
			queued := queuedSpan{span: span}
			if deferred {
				queued.operation = operationForMetric(span)
			}
			s.recordLocked(queued)
		}
	}
}

func (s *Service) recordLocked(record queuedSpan) bool {
	span := record.span
	if span.Validate() != nil || len(s.queue) == queueLimit {
		s.dropped++
		return false
	}
	// Typed deserialization copies caller-owned attribute maps and parent pointers.
	raw, err := span.MarshalJSON()
	if err != nil {
		s.dropped++
		return false
	}
	owned, err := telemetry.DecodeSpanRecord(raw)
	if err != nil {
		s.dropped++
		return false
	}
	if record.pagePaint {
		// Keep the admitted duration after cloning the span's mutable fields.
		owned.DurationMS = span.DurationMS
	}
	record.span = owned
	s.queue = append(s.queue, record)
	return true
}
func (s *Service) publishPoint(revision uint64, p telemetry.ResourcePoint) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.config.Enabled || s.revision != revision {
		return false
	}
	before := s.points.dropped
	s.points.merge(p)
	s.dropped += s.points.dropped - before
	return true
}
func (s *Service) Status() telemetry.Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	var next *int64
	if s.config.Enabled && !s.closed {
		n := s.nextAnalysisAt(s.config, time.Now().Unix())
		next = &n
	}
	return telemetry.Status{CollectorReady: s.ready, LastError: clonePointer(s.lastError), LastFlushAt: clonePointer(s.lastFlushAt), CollectorSendFailed: s.collectorFailed, CollectorQueueSize: s.collectorQueue, LastAnalysisAt: clonePointer(s.persisted.LastAnalysisAt), NextAnalysisAt: next, NativeProfilingSupported: runtime.GOOS == "darwin", Enabled: !s.closed && s.config.Enabled, CollectorVersion: collectorVersion, Queued: uint64(len(s.queue)), BufferedSamples: uint64(len(s.points.points) + len(s.logs)), Dropped: s.dropped, Exported: s.exported}
}

// Admission and WaitGroup.Add share the close fence; a timed-out Close retains
// its single join channel, so a subsequent Close can observe actual completion.
func (s *Service) beginJob() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.jobs.Add(1)
	return true
}
func (s *Service) endJob() { s.jobs.Done() }
func (s *Service) Close(ctx context.Context) error {
	s.profileLaunch.Lock()
	s.mu.Lock()
	if s.closeDone == nil {
		s.closed = true
		s.stopService()
		s.cancelProfile()
		s.cancelEpoch()
		s.closeDone = make(chan struct{})
		done := s.closeDone
		desktop := s.desktop
		go func() {
			if desktop != nil {
				_ = desktop.Close(context.Background())
			}
			s.jobs.Wait()
			if s.managed != nil {
				s.closeErr = s.managed.Close(context.Background())
			}
			s.mu.Lock()
			retained := s.retained
			s.mu.Unlock()
			remaining := make([]retainedFlush, 0, len(retained))
			for _, entry := range retained {
				// The prior error may only be the caller's canceled/timed Stop
				// wait. Recheck actual cleanup; never pin a lease merely because
				// that historical observation preceded successful kill/join.
				cleanupErr := entry.collector.Stop(context.Background())
				s.closeErr = errors.Join(s.closeErr, cleanupErr)
				// A joined cleanup may still have a historical I/O diagnostic
				// (for example, closing an already-closed log). The fence, not
				// the error alone, determines whether the usage lease is owned.
				runtimeJoined := s.managed == nil || s.managed.cleanupJoined()
				if entry.collector.cleanupJoined() && runtimeJoined {
					entry.lease.Close()
				} else {
					entry.err = cleanupErr
					remaining = append(remaining, entry)
				}
			}
			s.mu.Lock()
			s.retained = remaining
			s.shutdownComplete = len(remaining) == 0 && (s.managed == nil || s.managed.cleanupJoined())
			if s.closeErr != nil && s.shutdownComplete {
				s.lastError = stringPointer("Local telemetry collector cleanup completed with an error; see telemetry/collector.log.")
			}
			s.ready = false
			s.dropped += uint64(len(s.queue))
			s.queue = nil
			s.points = newPointBuffer()
			s.logs = nil
			s.mu.Unlock()
			close(done)
		}()
	}
	done := s.closeDone
	s.mu.Unlock()
	s.profileLaunch.Unlock()
	select {
	case <-done:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.shutdownComplete && s.closeErrorReported {
			return nil
		}
		s.closeErrorReported = true
		return s.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) pushLog(body any) {
	raw, err := json.Marshal(body)
	var owned any
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		err = decoder.Decode(&owned)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.dropped++
		return
	}
	if len(s.logs) >= logLimit {
		s.logs = s.logs[1:]
		s.dropped++
	}
	s.logs = append(s.logs, owned)
}

// ShutdownComplete is a readonly ownership receipt. A diagnostic Close error
// can coexist with true after all workers/child/rotation/lock cleanup joins;
// timeout/cancellation with live ownership remains false. Host teardown must
// check this receipt before closing the borrowed usage engine.
func (s *Service) ShutdownComplete() bool {
	s.mu.Lock()
	complete, done := s.shutdownComplete, s.closeDone
	s.mu.Unlock()
	if !complete || done == nil {
		return false
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}
