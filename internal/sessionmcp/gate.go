package sessionmcp

import (
	"context"
	"sync"
)

// Gate is the process-wide launch/activation boundary. Readers span complete
// launches; mutations take a writer through retirement and policy commit.
// FIFO admission prevents a new launch overtaking an activation writer.
type Gate struct {
	mu      sync.Mutex
	readers int
	writer  bool
	queue   []*gateWaiter
}
type gateWaiter struct {
	write, granted bool
	ready          chan struct{}
}
type Lease struct {
	once  sync.Once
	gate  *Gate
	write bool
}

var activation = NewGate()

func ActivationGate() *Gate                               { return activation }
func NewGate() *Gate                                      { return &Gate{} }
func (g *Gate) Read(ctx context.Context) (*Lease, error)  { return g.acquire(ctx, false) }
func (g *Gate) Write(ctx context.Context) (*Lease, error) { return g.acquire(ctx, true) }
func (g *Gate) acquire(ctx context.Context, write bool) (*Lease, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	w := &gateWaiter{write: write, ready: make(chan struct{})}
	g.mu.Lock()
	g.queue = append(g.queue, w)
	g.pump()
	g.mu.Unlock()
	select {
	case <-w.ready:
		return &Lease{gate: g, write: write}, nil
	case <-ctx.Done():
		g.mu.Lock()
		if w.granted {
			if write {
				g.writer = false
			} else {
				g.readers--
			}
		} else {
			for i, v := range g.queue {
				if v == w {
					g.queue = append(g.queue[:i], g.queue[i+1:]...)
					break
				}
			}
		}
		g.pump()
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}
func (g *Gate) pump() {
	if g.writer {
		return
	}
	for len(g.queue) > 0 {
		w := g.queue[0]
		if w.write {
			if g.readers > 0 {
				return
			}
			g.writer = true
		} else {
			g.readers++
		}
		g.queue = g.queue[1:]
		w.granted = true
		close(w.ready)
		if w.write {
			return
		}
	}
}
func (l *Lease) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		g := l.gate
		g.mu.Lock()
		if l.write {
			g.writer = false
		} else {
			g.readers--
		}
		g.pump()
		g.mu.Unlock()
	})
}
func (g *Gate) waitingWriters() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, w := range g.queue {
		if w.write {
			n++
		}
	}
	return n
}

// Raw cwd identity matches the source lock map; filesystem canonicalization is
// intentionally reserved for browser-session sharing, not launcher identity.
var cwdLocks = struct {
	sync.Mutex
	m map[string]*Gate
}{m: map[string]*Gate{}}

func lockCWD(ctx context.Context, cwd string) (*Lease, error) {
	cwdLocks.Lock()
	g := cwdLocks.m[cwd]
	if g == nil {
		g = NewGate()
		cwdLocks.m[cwd] = g
	}
	cwdLocks.Unlock()
	return g.Write(ctx)
}
