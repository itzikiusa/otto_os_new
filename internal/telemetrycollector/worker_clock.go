package telemetrycollector

import (
	"sync"
	"time"
)

// workerClock belongs to one service and is fixed before its workers launch.
// It controls worker wake registration and the sampling interval's timestamp;
// collector transport, drain, lease and analysis deadlines retain their clocks.
// The normal constructor always installs the actual monotonic wall clock.
type workerClock interface {
	Now() time.Time
	NewTimer(time.Duration) workerTimer
}
type workerTimer interface {
	C() <-chan time.Time
	Stop() bool
}
type realWorkerClock struct{}
type realWorkerTimer struct{ timer *time.Timer }

func (realWorkerClock) Now() time.Time { return time.Now() }
func (realWorkerClock) NewTimer(d time.Duration) workerTimer {
	return realWorkerTimer{time.NewTimer(d)}
}
func (t realWorkerTimer) C() <-chan time.Time { return t.timer.C }
func (t realWorkerTimer) Stop() bool          { return t.timer.Stop() }

// Concrete observation-only barriers for owned worker lifecycle tests. Nil in
// normal services; they never replace a loop, publication, export or lock path.
// Install before launch. Receipts cannot stall the workers or change admission.
type workerBarriers struct {
	samplingParked    chan struct{}
	exportLockEntered chan struct{}
	exportLockOnce    sync.Once
}

func (b *workerBarriers) noteSamplingParked() {
	if b == nil || b.samplingParked == nil {
		return
	}
	select {
	case b.samplingParked <- struct{}{}:
	default:
	}
}
func (b *workerBarriers) noteExportLock() {
	if b == nil || b.exportLockEntered == nil {
		return
	}
	b.exportLockOnce.Do(func() { close(b.exportLockEntered) })
}
