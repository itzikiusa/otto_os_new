package pty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"otto/internal/core"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var ErrControlChanged = errors.New("terminal control changed")

type InputAuthorization struct {
	Epoch    *atomic.Uint64
	Expected uint64
}

func NewInputAuthorization() *InputAuthorization {
	epoch := new(atomic.Uint64)
	return &InputAuthorization{Epoch: epoch, Expected: epoch.Load()}
}
func (a *InputAuthorization) Revoke() {
	if a != nil && a.Epoch != nil {
		a.Epoch.Add(1)
	}
}
func WriteAuthorized(writer io.Writer, data []byte, auth *InputAuthorization) error {
	for len(data) > 0 {
		if auth != nil && (auth.Epoch == nil || auth.Epoch.Load() != auth.Expected) {
			return ErrControlChanged
		}
		n := len(data)
		if auth != nil {
			n = min(n, 256)
		}
		written, err := writer.Write(data[:n])
		if written < 0 || written > n {
			return io.ErrShortWrite
		}
		data = data[written:]
		if err != nil {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
	}
	if f, ok := writer.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

type EchoStats struct {
	LastMS  uint64 `json:"last_ms"`
	AvgMS   uint64 `json:"avg_ms"`
	MaxMS   uint64 `json:"max_ms"`
	Samples uint64 `json:"samples"`
}
type echoClock struct {
	epoch                   time.Time
	pending                 atomic.Uint64
	mu                      sync.Mutex
	last, max, avg, samples uint64
}

func newEchoClock() *echoClock { return &echoClock{epoch: time.Now()} }
func (c *echoClock) inputWritten() {
	c.pending.CompareAndSwap(0, uint64(time.Since(c.epoch).Microseconds())+1)
}
func (c *echoClock) output() {
	if c.pending.Load() == 0 {
		return
	}
	pending := c.pending.Swap(0)
	if pending != 0 {
		now := uint64(time.Since(c.epoch).Microseconds())
		c.record(now - min(now, pending-1))
	}
}
func (c *echoClock) record(us uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last = us
	c.max = max(c.max, us)
	if c.samples == 0 {
		c.avg = us << 3
	} else {
		c.avg = c.avg - (c.avg >> 3) + us
	}
	c.samples++
}
func (c *echoClock) stats() EchoStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return EchoStats{LastMS: c.last / 1000, AvgMS: (c.avg >> 3) / 1000, MaxMS: c.max / 1000, Samples: c.samples}
}

type inputJob struct {
	data []byte
	auth *InputAuthorization
	done chan error
}
type inputQueue struct {
	jobs   chan inputJob
	closed chan struct{}
	once   sync.Once
}

func closedInput() error {
	return core.Error{Kind: core.Internal, Detail: "pty write: input closed (the process is gone)"}
}
func newInputQueue(writer io.Writer, clock *echoClock) *inputQueue {
	q := &inputQueue{jobs: make(chan inputJob, 256), closed: make(chan struct{})}
	go func() {
		defer q.close()
		for {
			select {
			case <-q.closed:
				return
			case job := <-q.jobs:
				rawErr := WriteAuthorized(writer, job.data, job.auth)
				err := rawErr
				if err == nil {
					clock.inputWritten()
				} else if errors.Is(err, ErrControlChanged) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
					err = core.Error{Kind: core.Forbidden, Detail: "terminal control changed"}
				} else if isDeliveryUnknown(err) {
					err = core.Error{Kind: core.Conflict, Detail: "input delivery unknown — check the terminal before resending (" + err.Error() + ")"}
				} else {
					err = core.Error{Kind: core.Internal, Detail: "pty write: " + err.Error()}
				}
				job.done <- err
				if err != nil {
					var domain core.Error
					if (!errors.As(err, &domain) || domain.Kind != core.Forbidden) && !errors.Is(rawErr, syscall.ECONNRESET) && !isDeliveryUnknown(rawErr) {
						return
					}
				}
			}
		}
	}()
	return q
}
func (q *inputQueue) close() { q.once.Do(func() { close(q.closed) }) }
func (q *inputQueue) job(data []byte, auth *InputAuthorization) inputJob {
	var copyAuth *InputAuthorization
	if auth != nil {
		value := *auth
		copyAuth = &value
	}
	return inputJob{data: append([]byte(nil), data...), auth: copyAuth, done: make(chan error, 1)}
}
func (q *inputQueue) write(data []byte) error {
	job := q.job(data, nil)
	select {
	case <-q.closed:
		return closedInput()
	default:
	}
	select {
	case <-q.closed:
		return closedInput()
	case q.jobs <- job:
	}
	select {
	case err := <-job.done:
		return err
	case <-q.closed:
		select {
		case err := <-job.done:
			return err
		default:
			return closedInput()
		}
	}
}
func (q *inputQueue) writeAsync(ctx context.Context, data []byte, timeout time.Duration, auth *InputAuthorization) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	job := q.job(data, auth)
	select {
	case <-q.closed:
		return closedInput()
	default:
	}
	select {
	case <-q.closed:
		return closedInput()
	case q.jobs <- job:
	default:
		return core.Error{Kind: core.Conflict, Detail: "session is not accepting input (its input queue is full — the process is not reading its terminal)"}
	}
	timer := time.NewTimer(max(timeout, 0))
	defer timer.Stop()
	select {
	case err := <-job.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-q.closed:
		select {
		case err := <-job.done:
			return err
		default:
			return closedInput()
		}
	case <-timer.C:
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("session is not accepting input (not drained within %ds; still queued)", int64(max(timeout, 0)/time.Second))}
	}
}
