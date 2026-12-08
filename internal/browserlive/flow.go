package browserlive

import "time"

const Window = 2
const StartLevel = 1

type CastParams struct {
	Quality       uint8
	EveryNthFrame uint32
}

var Levels = [5]CastParams{{80, 1}, {65, 1}, {50, 1}, {40, 2}, {35, 3}}

type flight struct {
	seq uint64
	at  time.Time
}
type heldFrame[T any] struct {
	seq  uint64
	item T
}

// ViewerFlow bounds retained frame storage to two timestamps and one newest item.
type ViewerFlow[T any] struct {
	inFlight      []flight
	pending       *heldFrame[T]
	rtt           *float64
	sent, dropped uint64
}

func (f *ViewerFlow[T]) HasCapacity() bool { return len(f.inFlight) < Window }
func (f *ViewerFlow[T]) Offer(seq uint64, item T, now time.Time) (T, bool) {
	if f.HasCapacity() {
		f.inFlight = append(f.inFlight, flight{seq, now})
		f.sent++
		return item, true
	}
	if f.pending != nil {
		f.dropped++
	}
	f.pending = &heldFrame[T]{seq, item}
	var z T
	return z, false
}
func (f *ViewerFlow[T]) Ack(seq uint64, now time.Time) (T, bool) {
	var sample *float64
	for len(f.inFlight) > 0 {
		v := f.inFlight[0]
		if v.seq > seq {
			break
		}
		f.inFlight = f.inFlight[1:]
		if v.seq == seq {
			ms := float64(max(time.Duration(0), now.Sub(v.at))) / float64(time.Millisecond)
			sample = &ms
		}
	}
	if sample != nil {
		v := *sample
		if f.rtt != nil {
			v = *f.rtt*.7 + v*.3
		}
		f.rtt = &v
	}
	if f.HasCapacity() && f.pending != nil {
		v := f.pending
		f.pending = nil
		f.inFlight = append(f.inFlight, flight{v.seq, now})
		f.sent++
		return v.item, true
	}
	var z T
	return z, false
}
func (f *ViewerFlow[T]) RTTMillis() *float64 {
	if f.rtt == nil {
		return nil
	}
	v := *f.rtt
	return &v
}
func (f *ViewerFlow[T]) TakeCounters() (uint64, uint64) {
	a, b := f.sent, f.dropped
	f.sent = 0
	f.dropped = 0
	return a, b
}

type Adaptive struct {
	level         int
	lastChange    time.Time
	sent, dropped uint64
	worstRTT      float64
}

func NewAdaptive(now time.Time) *Adaptive { return &Adaptive{level: StartLevel, lastChange: now} }
func (a *Adaptive) Params() CastParams    { return Levels[a.level] }
func (a *Adaptive) Level() int            { return a.level }
func (a *Adaptive) Observe(rtt *float64, sent, dropped uint64) {
	a.sent += sent
	a.dropped += dropped
	if rtt != nil && *rtt > a.worstRTT {
		a.worstRTT = *rtt
	}
}
func (a *Adaptive) Decide(now time.Time) (CastParams, bool) {
	since := max(time.Duration(0), now.Sub(a.lastChange))
	if since < 3*time.Second || a.sent+a.dropped == 0 {
		return CastParams{}, false
	}
	ratio := float64(a.dropped) / float64(a.sent+a.dropped)
	rtt := a.worstRTT
	a.sent = 0
	a.dropped = 0
	a.worstRTT = 0
	if (rtt > 450 || ratio > .35) && a.level+1 < len(Levels) {
		a.level++
		a.lastChange = now
		return a.Params(), true
	}
	if rtt < 150 && ratio < .05 && since >= 6*time.Second && a.level > 0 {
		a.level--
		a.lastChange = now
		return a.Params(), true
	}
	return CastParams{}, false
}
