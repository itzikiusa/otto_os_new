package websocket

import (
	"context"
	"errors"
)

// The source shares four permits across snapshot capture/format/base64 and
// search work, rather than allocating one semaphore per transport or viewer.
var terminalWorkPermits = make(chan struct{}, 4)
var errTerminalWorkPanic = errors.New("terminal worker panicked")

func terminalWork[T any](ctx context.Context, job func() T) (result T, err error) {
	if e := ctx.Err(); e != nil {
		return result, e
	}
	select {
	case terminalWorkPermits <- struct{}{}:
	case <-ctx.Done():
		return result, ctx.Err()
	}
	defer func() {
		<-terminalWorkPermits
		if recover() != nil {
			var zero T
			result = zero
			err = errTerminalWorkPanic
		}
	}()
	if e := ctx.Err(); e != nil {
		return result, e
	}
	return job(), nil
}
