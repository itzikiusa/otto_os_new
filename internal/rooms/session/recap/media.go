package recap

import (
	"context"
	"math"
	"otto/internal/core"
	"otto/internal/rooms/session/engines"
	"sync"
)

type AudioWindow struct {
	Start uint64
	End   *uint64
}
type Sequence struct{ Sequence, Offset uint64 }
type Sequences map[string]Sequence

func (s *Sequences) Accept(key string, seq, offset uint64, screen bool) error {
	last, ok := (*s)[key]
	if seq == 0 || ok && (seq <= last.Sequence || offset < last.Offset || screen && offset-last.Offset < 15000) {
		return core.Error{Kind: core.Conflict, Detail: "Duplicate, reordered or too frequent capture chunk"}
	}
	if *s == nil {
		*s = Sequences{}
	}
	(*s)[key] = Sequence{seq, offset}
	return nil
}
func addSaturating(n, add uint64) uint64 {
	if n > math.MaxUint64-add {
		return math.MaxUint64
	}
	return n + add
}
func AudioInterval(windows []AudioWindow, offset, end uint64) bool {
	for _, w := range windows {
		if addSaturating(offset, 500) >= w.Start && (w.End == nil || end <= addSaturating(*w.End, 500)) {
			return true
		}
	}
	return false
}
func ValidateAudio(b []byte, duration uint64) error {
	actual, e := engines.ValidateWAV(b)
	if e != nil {
		return e
	}
	diff := max(actual, duration) - min(actual, duration)
	if duration == 0 || duration > 30000 || diff > 1 {
		return core.Error{Kind: core.Invalid, Detail: "WAV duration does not match metadata"}
	}
	return nil
}

// Control is the capture watch channel's cancellation projection. A published
// Finalizing state keeps accepted recognition alive; revocation or a new epoch
// cancels the captured generation and cannot target a replacement operation.
// One shared context per epoch avoids watcher/prefetch goroutines per upload.
type Control struct {
	mu     sync.Mutex
	view   Capture
	ctx    context.Context
	cancel context.CancelFunc
	closed bool
}

func NewControl(view Capture) *Control {
	ctx, cancel := context.WithCancel(context.Background())
	return &Control{view: view, ctx: ctx, cancel: cancel}
}
func processing(view Capture) bool { return view.State == Capturing || view.State == Finalizing }
func (c *Control) Publish(view Capture) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if view.Epoch != c.view.Epoch || !processing(view) {
		c.cancel()
		c.ctx, c.cancel = context.WithCancel(context.Background())
	}
	c.view = view
}
func (c *Control) WhileConsented(parent context.Context, epoch uint64) (context.Context, context.CancelFunc, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || parent.Err() != nil || !processing(c.view) || c.view.Epoch != epoch {
		return nil, func() {}, false
	}
	ctx, cancel := context.WithCancel(c.ctx)
	stop := context.AfterFunc(parent, cancel)
	return ctx, func() { stop(); cancel() }, true
}
func (c *Control) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.closed = true
		c.cancel()
	}
}
