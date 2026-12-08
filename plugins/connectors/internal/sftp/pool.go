package sftp

import (
	"context"
	"encoding/json"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"sync"
	"time"
)

const PoolCapacity = 32
const PoolIdle = time.Minute

type PoolOptions struct {
	Session Options
	Factory func(Options) (*Session, error)
}
type poolEntry struct {
	session *Session
	touched time.Time
	refs    int
}
type Pool struct {
	mu              sync.Mutex
	entries         map[string]*poolEntry
	o               PoolOptions
	life            context.Context
	cancel          context.CancelFunc
	started, closed bool
	pruneDone       chan struct{}
	closeDone       chan struct{}
	closeOnce       sync.Once
	retiring        sync.WaitGroup
}
type Lease struct {
	Session *Session
	release func()
	once    sync.Once
}

func (l *Lease) Release() {
	if l != nil {
		l.once.Do(func() {
			if l.release != nil {
				l.release()
			}
		})
	}
}
func NewPool(o PoolOptions) *Pool {
	life := o.Session.Lifecycle
	if life == nil {
		life = context.Background()
	}
	life, cancel := context.WithCancel(life)
	if o.Factory == nil {
		o.Factory = NewSession
	}
	return &Pool{entries: map[string]*poolEntry{}, o: o, life: life, cancel: cancel, pruneDone: make(chan struct{}), closeDone: make(chan struct{})}
}
func (p *Pool) lease(e *poolEntry) *Lease {
	e.refs++
	return &Lease{Session: e.session, release: func() { p.mu.Lock(); e.refs--; p.mu.Unlock() }}
}
func (p *Pool) pruneLocked(now time.Time) []*Session {
	var expired []*Session
	for k, e := range p.entries {
		if e.refs == 0 && now.Sub(e.touched) >= PoolIdle {
			expired = append(expired, e.session)
			delete(p.entries, k)
		}
	}
	p.retiring.Add(len(expired))
	return expired
}
func closeSessions(sessions []*Session) {
	for _, s := range sessions {
		s.Close(context.Background())
	}
}
func (p *Pool) closeExpired(sessions []*Session) {
	for _, s := range sessions {
		s.Close(context.Background())
		p.retiring.Done()
	}
}
func (p *Pool) Acquire(user, connection string, params Params) (*Lease, error) {
	// JSON values, rather than pointer identity, key independently supplied profiles.
	raw, _ := json.Marshal(struct {
		User, Connection string
		Params           Params
	}{user, connection, params})
	key := string(raw)
	p.mu.Lock()
	if p.closed || p.life.Err() != nil {
		p.mu.Unlock()
		return nil, context.Canceled
	}
	if !p.started {
		p.started = true
		go p.pruneLoop()
	}
	if e, ok := p.entries[key]; ok {
		e.touched = time.Now()
		lease := p.lease(e)
		p.mu.Unlock()
		return lease, nil
	}
	expired := p.pruneLocked(time.Now())
	if len(p.entries) >= PoolCapacity {
		oldestKey := ""
		var oldest *poolEntry
		for k, e := range p.entries {
			if e.refs == 0 && (oldest == nil || e.touched.Before(oldest.touched)) {
				oldestKey = k
				oldest = e
			}
		}
		if oldest == nil {
			p.mu.Unlock()
			p.closeExpired(expired)
			return nil, core.Error{Kind: core.Conflict, Detail: "all SFTP sessions are busy; retry after a transfer finishes"}
		}
		delete(p.entries, oldestKey)
		expired = append(expired, oldest.session)
		p.retiring.Add(1)
	}
	o := p.o.Session
	o.Params = cloneParams(params)
	o.Lifecycle = p.life
	session, err := p.o.Factory(o)
	if err != nil {
		p.mu.Unlock()
		p.closeExpired(expired)
		return nil, err
	}
	e := &poolEntry{session: session, touched: time.Now()}
	p.entries[key] = e
	lease := p.lease(e)
	p.mu.Unlock()
	p.closeExpired(expired)
	return lease, nil
}
func cloneParams(p Params) Params {
	clone := func(v *string) *string {
		if v == nil {
			return nil
		}
		c := *v
		return &c
	}
	p.User = clone(p.User)
	p.IdentityFile = clone(p.IdentityFile)
	p.Jump = clone(p.Jump)
	if p.Port != nil {
		port := *p.Port
		p.Port = &port
	}
	return p
}
func (p *Pool) Prune() {
	p.mu.Lock()
	expired := p.pruneLocked(time.Now())
	p.mu.Unlock()
	p.closeExpired(expired)
}
func (p *Pool) Len() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.entries) }
func (p *Pool) pruneLoop() {
	defer close(p.pruneDone)
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-p.life.Done():
			return
		case <-tick.C:
			p.Prune()
		}
	}
}
func (p *Pool) Close(ctx context.Context) error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.cancel()
		started := p.started
		sessions := make([]*Session, 0, len(p.entries))
		for _, e := range p.entries {
			sessions = append(sessions, e.session)
		}
		p.entries = map[string]*poolEntry{}
		p.mu.Unlock()
		go func() {
			if started {
				<-p.pruneDone
			}
			closeSessions(sessions)
			p.retiring.Wait()
			close(p.closeDone)
		}()
	})
	select {
	case <-p.closeDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
