package product

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"otto/internal/productrepo"
	"otto/internal/runcancel"
)

const watchMaxConcurrentPolls = 4
const watchScanInterval = 60 * time.Second
const watchReconcileTimeout = 180 * time.Second

type watchPollTask struct{ done chan struct{} }

// This is the source PollTasks future-admission primitive. Business work is
// always Watcher.pollStory; fixture work functions exercise ownership only.
type watchPollTasks struct {
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	tasks     map[string]*watchPollTask
	claims    *runcancel.Registry
	wg        sync.WaitGroup
	closeOnce sync.Once
	done      chan struct{}
}

func newWatchPollTasks(ctx context.Context) *watchPollTasks {
	owned, cancel := context.WithCancel(ctx)
	return &watchPollTasks{ctx: owned, cancel: cancel, tasks: map[string]*watchPollTask{}, claims: runcancel.New(), done: make(chan struct{})}
}
func (p *watchPollTasks) TrySpawn(id string, work func(context.Context)) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.ctx.Err() != nil {
		return false
	}
	// JoinSet retains settled tasks until try_join_next; reap before capacity.
	for key, task := range p.tasks {
		select {
		case <-task.done:
			delete(p.tasks, key)
		default:
		}
	}
	if len(p.tasks) >= watchMaxConcurrentPolls {
		return false
	}
	if _, exists := p.tasks[id]; exists {
		return false
	}
	claim, claimed := p.claims.Claim(id)
	if !claimed {
		return false
	}
	task := &watchPollTask{make(chan struct{})}
	p.tasks[id] = task
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		defer close(task.done)
		defer claim.Close()
		defer func() {
			if recover() != nil {
				slog.Warn("story watcher: owned poll panicked", "story", id)
			}
		}()
		work(p.ctx)
	}()
	return true
}
func (p *watchPollTasks) Len() int              { p.mu.Lock(); defer p.mu.Unlock(); return len(p.tasks) }
func (p *watchPollTasks) IsLive(id string) bool { return p.claims.IsLive(id) }
func (p *watchPollTasks) Close(ctx context.Context) error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.cancel()
		p.mu.Unlock()
		go func() { p.wg.Wait(); close(p.done) }()
	})
	select {
	case <-p.done:
		return nil
	default:
	}
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func prioritizeWatched(stories []productrepo.ProductStory, last map[string]time.Time) {
	sort.SliceStable(stories, func(i, j int) bool {
		a, aOK := last[stories[i].ID]
		b, bOK := last[stories[j].ID]
		if aOK != bOK {
			return !aOK
		}
		if !aOK {
			return false
		}
		return a.Before(b)
	})
}
