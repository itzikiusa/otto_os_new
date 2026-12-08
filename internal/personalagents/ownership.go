package personalagents

import (
	"context"
	"golang.org/x/sync/semaphore"
	"os"
	"strconv"
	"strings"
	"sync"
)

// RunPool is the fair process-wide source semaphore. Explicit pools allow
// private fixtures to own all permits without mutating the process environment.
type RunPool struct{ slots *semaphore.Weighted }

func NewRunPool(limit uint64) *RunPool {
	maximum := uint64(^uint(0) >> 3)
	if limit > maximum {
		panic("personal-agent permits exceed source Tokio semaphore maximum")
	}
	return &RunPool{semaphore.NewWeighted(int64(limit))}
}
func (p *RunPool) Acquire(ctx context.Context) (func(), error) {
	if e := p.slots.Acquire(ctx, 1); e != nil {
		return nil, e
	}
	var once sync.Once
	return func() { once.Do(func() { p.slots.Release(1) }) }, nil
}
func ConcurrencyFromEnv(raw *string) uint64 {
	if raw != nil {
		s := *raw
		if strings.HasPrefix(s, "+") {
			s = s[1:]
		}
		n, e := strconv.ParseUint(s, 10, strconv.IntSize)
		if e == nil && n > 0 {
			return n
		}
	}
	return 2
}

var processPool struct {
	sync.Once
	pool *RunPool
}

func ProcessRunPool(lookup func(string) (string, bool)) *RunPool {
	processPool.Do(func() {
		if lookup == nil {
			lookup = os.LookupEnv
		}
		var raw *string
		if v, ok := lookup("OTTO_PERSONAL_MAX_CONCURRENT"); ok {
			raw = &v
		}
		processPool.pool = NewRunPool(ConcurrencyFromEnv(raw))
	})
	return processPool.pool
}

type AgentClaim struct {
	id   string
	once sync.Once
}

var agentClaims = struct {
	sync.Mutex
	active map[string]bool
}{active: map[string]bool{}}

func ClaimIdle(id string) *AgentClaim {
	agentClaims.Lock()
	defer agentClaims.Unlock()
	if agentClaims.active[id] {
		return nil
	}
	agentClaims.active[id] = true
	return &AgentClaim{id: id}
}
func (c *AgentClaim) Release() {
	c.once.Do(func() { agentClaims.Lock(); delete(agentClaims.active, c.id); agentClaims.Unlock() })
}
func AgentInFlight(id string) bool {
	agentClaims.Lock()
	defer agentClaims.Unlock()
	return agentClaims.active[id]
}

type runCancel struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

var runCancels = struct {
	sync.Mutex
	active map[string]*runCancel
}{active: map[string]*runCancel{}}

func registerRunCancel(id string) *runCancel {
	ctx, cancel := context.WithCancel(context.Background())
	r := &runCancel{id: id, ctx: ctx, cancel: cancel}
	runCancels.Lock()
	runCancels.active[id] = r
	runCancels.Unlock()
	return r
}
func (r *runCancel) release() {
	r.once.Do(func() { runCancels.Lock(); delete(runCancels.active, r.id); runCancels.Unlock() })
}
func CancelRun(id string) bool {
	runCancels.Lock()
	defer runCancels.Unlock()
	r := runCancels.active[id]
	if r == nil {
		return false
	}
	r.cancel()
	return true
}
