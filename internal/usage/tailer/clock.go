package tailer

import "time"

// Clock owns the loop's time and timers. Nil Options.Clock uses native time;
// injected clocks must retain the same timer cancellation and delivery contract.
type Clock interface {
	Now() time.Time
	NewTimer(time.Duration) Timer
}

type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

type wallClock struct{}
type wallTimer struct{ timer *time.Timer }

func (wallClock) Now() time.Time                 { return time.Now() }
func (wallClock) NewTimer(d time.Duration) Timer { return wallTimer{time.NewTimer(d)} }
func (timer wallTimer) C() <-chan time.Time      { return timer.timer.C }
func (timer wallTimer) Stop() bool               { return timer.timer.Stop() }
