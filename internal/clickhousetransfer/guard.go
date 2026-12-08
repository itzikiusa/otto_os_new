package clickhousetransfer

import (
	"context"
	"io"
	"sync"

	"otto/internal/streamguard"
)

// Console stream guards end normally on denial. A transfer consuming such a
// prefix must instead fail, so retain the actual refusal alongside the shared
// guard's timing, idle checks, cancellation and joined reader lifecycle.
type transferGuard struct {
	io.ReadCloser
	ctx   context.Context
	state *guardState
}
type guardState struct {
	mu  sync.Mutex
	err error
}

func (g *transferGuard) Read(p []byte) (int, error) {
	n, e := g.ReadCloser.Read(p)
	g.state.mu.Lock()
	refused := g.state.err
	g.state.mu.Unlock()
	if refused != nil {
		return n, refused
	}
	if g.ctx.Err() != nil {
		return n, g.ctx.Err()
	}
	return n, e
}
func guardBody(ctx context.Context, body io.ReadCloser, authorize func(context.Context) error) (io.ReadCloser, error) {
	state := &guardState{}
	guard, e := streamguard.GuardBody(ctx, body, func(ctx context.Context) bool {
		e := authorize(ctx)
		if e != nil {
			state.mu.Lock()
			state.err = e
			state.mu.Unlock()
		}
		return e == nil
	})
	if e != nil {
		return nil, e
	}
	return &transferGuard{ReadCloser: guard, ctx: ctx, state: state}, nil
}
