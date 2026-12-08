package websocket

import (
	"context"
	"sync"
	"sync/atomic"
)

const terminalInputBudget = 1024 * 1024
const terminalInputDefer = 1024 * 1024
const terminalInputCoalesce = 64 * 1024

type terminalInputJob struct {
	data     []byte
	user     bool
	previous *uint64
	cost     int
}

// terminalInputQueue keeps PTY delivery off the socket loop. Only the socket
// owns deferred; the worker owns delivery. Byte permits cover queued/in-flight
// jobs, while deferred bytes independently govern whether client reads proceed.
type terminalInputQueue struct {
	ctx            context.Context
	mu             sync.Mutex
	jobs           []terminalInputJob
	budget         int
	closing        bool
	deferred       []terminalInputJob
	deferredBytes  int
	allowed        atomic.Bool
	wake, capacity chan struct{}
	results        chan error
	done           chan struct{}
	write          func(context.Context, []byte, bool) error
	revert         func(*uint64)
}

func newTerminalInputQueue(ctx context.Context, write func(context.Context, []byte, bool) error, revert func(*uint64)) *terminalInputQueue {
	q := &terminalInputQueue{ctx: ctx, budget: terminalInputBudget, wake: make(chan struct{}, 1), capacity: make(chan struct{}, 1), results: make(chan error, 64), done: make(chan struct{}), write: write, revert: revert}
	q.allowed.Store(true)
	go q.run()
	return q
}
func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
func (q *terminalInputQueue) try(job terminalInputJob) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closing || job.cost > q.budget {
		return false
	}
	q.budget -= job.cost
	q.jobs = append(q.jobs, job)
	signal(q.wake)
	return true
}
func (q *terminalInputQueue) Push(data []byte, user bool, previous *uint64) {
	if previous != nil {
		v := *previous
		previous = &v
	}
	job := terminalInputJob{data, user, previous, max(1, min(len(data), terminalInputBudget))}
	if len(q.deferred) == 0 && q.try(job) {
		return
	}
	q.deferred = append(q.deferred, job)
	q.deferredBytes += len(data)
}
func (q *terminalInputQueue) Reading() bool             { return q.deferredBytes < terminalInputDefer }
func (q *terminalInputQueue) Capacity() <-chan struct{} { return q.capacity }
func (q *terminalInputQueue) Results() <-chan error     { return q.results }
func (q *terminalInputQueue) Flush() {
	for len(q.deferred) > 0 {
		job := q.deferred[0]
		if !q.try(job) {
			return
		}
		q.deferred[0] = terminalInputJob{}
		q.deferred = q.deferred[1:]
		q.deferredBytes -= len(job.data)
	}
	q.deferred = nil
}
func (q *terminalInputQueue) Revoke() { q.allowed.Store(false) }

// Close drops the sender, as in the source: already queued jobs finish, while
// socket-owned deferred jobs are dropped. Cancellation interrupts the worker.
func (q *terminalInputQueue) Close() {
	q.mu.Lock()
	q.closing = true
	q.mu.Unlock()
	signal(q.wake)
	<-q.done
}
func (q *terminalInputQueue) run() {
	defer close(q.done)
	for {
		q.mu.Lock()
		if len(q.jobs) == 0 {
			closing := q.closing
			q.mu.Unlock()
			if closing {
				return
			}
			select {
			case <-q.wake:
				continue
			case <-q.ctx.Done():
				return
			}
		}
		job := q.jobs[0]
		q.jobs[0] = terminalInputJob{}
		q.jobs = q.jobs[1:]
		for len(job.data) < terminalInputCoalesce && len(q.jobs) > 0 && q.jobs[0].user == job.user {
			next := q.jobs[0]
			q.jobs[0] = terminalInputJob{}
			q.jobs = q.jobs[1:]
			job.data = append(job.data, next.data...)
			job.cost += next.cost
		}
		q.mu.Unlock()
		var e error
		allowed := q.allowed.Load()
		if allowed {
			e = q.write(q.ctx, job.data, job.user)
		}
		q.mu.Lock()
		q.budget += job.cost
		q.mu.Unlock()
		signal(q.capacity)
		if !allowed {
			continue
		}
		if e != nil && job.user {
			q.revert(job.previous)
		}
		select {
		case q.results <- e:
		default:
		}
	}
}
