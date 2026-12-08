package skillevalscore

import (
	"context"
	"sync/atomic"
)

// CancellableContext lends the source AtomicBool observer to owned publication
// calls. The caller must defer stop, which cancels and joins this observer.
// Mapping a tripped flag to a domain error remains the caller's responsibility.
func CancellableContext(parent context.Context, flag *atomic.Bool) (context.Context, func()) {
	return cancellationContext(parent, flag)
}
