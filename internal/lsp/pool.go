package lsp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

const IdleTimeout = time.Minute
const DataCapacity = 1024
const ClientCapacity = 1024
const ServerCapacity = 256
const WriteQueueMaxBytes = 8 * 1024 * 1024

type PoolKey struct{ Owner, Lang, Root string }
type ServerIO struct {
	Reader io.ReadCloser
	Writer io.WriteCloser
	Close  func(context.Context) error
}
type Spawner func(context.Context, PoolKey, string, []string) (ServerIO, error)
type PoolOptions struct {
	Spawn    Spawner
	Idle     time.Duration
	WriteCap int
}
type Pool struct {
	mu         sync.Mutex
	entries    map[PoolKey]*entry
	owners     map[*entry]struct{}
	nextClient uint64
	closed     bool
	life       context.Context
	cancel     context.CancelFunc
	o          PoolOptions
}
type control struct {
	id               uint64
	out              chan string
	cancelReferences *referenceQuery
}
type data struct {
	id         uint64
	text       string
	references *referenceQuery
}
type entry struct {
	pool     *Pool
	key      PoolKey
	io       ServerIO
	data     chan data
	wake     chan struct{}
	ctlMu    sync.Mutex
	controls []control
	done     chan struct{}
	closeErr error
	closing  bool
}
type Attached struct {
	id     uint64
	e      *entry
	out    chan string
	mu     sync.Mutex
	closed bool
}

func NewPool(parent context.Context, o PoolOptions) (*Pool, error) {
	if parent == nil || o.Spawn == nil {
		return nil, fmt.Errorf("LSP pool requires lifetime and stdio owner")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	if o.Idle <= 0 {
		o.Idle = IdleTimeout
	}
	if o.WriteCap <= 0 {
		o.WriteCap = WriteQueueMaxBytes
	}
	life, cancel := context.WithCancel(parent)
	return &Pool{entries: map[PoolKey]*entry{}, owners: map[*entry]struct{}{}, nextClient: 1, life: life, cancel: cancel, o: o}, nil
}
func (p *Pool) LiveServers() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.entries) }
func (e *entry) control(c control) {
	e.ctlMu.Lock()
	e.controls = append(e.controls, c)
	e.ctlMu.Unlock()
	select {
	case e.wake <- struct{}{}:
	default:
	}
}
func (e *entry) takeControls() []control {
	e.ctlMu.Lock()
	defer e.ctlMu.Unlock()
	v := e.controls
	e.controls = nil
	return v
}
func (p *Pool) Attach(ctx context.Context, key PoolKey, command string, args []string) (*Attached, error) {
	if ctx == nil {
		return nil, fmt.Errorf("LSP attach requires context")
	}
	if er := ctx.Err(); er != nil {
		return nil, er
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.life.Err() != nil {
		return nil, fmt.Errorf("LSP pool closed")
	}
	e := p.entries[key]
	if e == nil || e.closing {
		server, er := p.o.Spawn(ctx, key, command, append([]string{}, args...))
		if er != nil {
			return nil, er
		}
		if server.Reader == nil || server.Writer == nil || server.Close == nil {
			if server.Close != nil {
				_ = server.Close(ctx)
			}
			return nil, fmt.Errorf("LSP server requires owned readable/writable stdio and join")
		}
		e = &entry{pool: p, key: key, io: server, data: make(chan data, DataCapacity), wake: make(chan struct{}, 1), done: make(chan struct{})}
		p.entries[key] = e
		p.owners[e] = struct{}{}
		go e.run()
	}
	id := p.nextClient
	p.nextClient++
	out := make(chan string, ClientCapacity)
	e.control(control{id: id, out: out})
	return &Attached{id: id, e: e, out: out}, nil
}
func (a *Attached) Messages() <-chan string { return a.out }
func (a *Attached) Send(ctx context.Context, text string) bool {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed || ctx == nil {
		return false
	}
	select {
	case <-a.e.done:
		return false
	case <-a.e.pool.life.Done():
		return false
	default:
	}
	select {
	case <-ctx.Done():
		return false
	case <-a.e.pool.life.Done():
		return false
	case <-a.e.done:
		return false
	case a.e.data <- data{id: a.id, text: text}:
		return true
	}
}
func (a *Attached) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed {
		a.closed = true
		a.e.control(control{id: a.id})
	}
}
func (e *entry) run() {
	p := e.pool
	ctx, cancel := context.WithCancel(p.life)
	defer cancel()
	defer close(e.done)
	writes := make(chan []byte)
	drained := make(chan int, 1)
	read := make(chan []byte, ServerCapacity)
	readerDone := make(chan struct{})
	writerDone := make(chan struct{})
	writerFailed := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer close(read)
		r := bufio.NewReader(e.io.Reader)
		for {
			b, er := ReadMessage(r)
			if er != nil {
				return
			}
			select {
			case read <- b:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		defer close(writerDone)
		for {
			select {
			case <-ctx.Done():
				return
			case b, ok := <-writes:
				if !ok {
					return
				}
				er := WriteMessage(e.io.Writer, b)
				select {
				case drained <- len(b):
				case <-ctx.Done():
					return
				}
				if er != nil {
					close(writerFailed)
					return
				}
			}
		}
	}()
	var queue [][]byte
	backlog := 0
	m := newMux(func(b []byte) { queue = append(queue, append([]byte{}, b...)); backlog += len(b) })
	timer := time.NewTimer(p.o.Idle)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	var idle <-chan time.Time
	alive := true
	for alive {
		for _, c := range e.takeControls() {
			m.onControl(c)
		}
		if len(m.clients) == 0 {
			if idle == nil {
				timer.Reset(p.o.Idle)
				idle = timer.C
			}
		} else {
			if idle != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				idle = nil
			}
		}
		var input <-chan data
		if backlog < p.o.WriteCap {
			input = e.data
		}
		var output chan []byte
		var first []byte
		if len(queue) > 0 {
			output = writes
			first = queue[0]
		}
		select {
		case <-ctx.Done():
			alive = false
		case <-e.wake:
		case d := <-input:
			for _, c := range e.takeControls() {
				m.onControl(c)
			}
			if d.references != nil {
				m.requestReferences(d.references)
			} else {
				m.onClient(d.id, d.text)
			}
		case output <- first:
			queue[0] = nil
			queue = queue[1:]
		case n := <-drained:
			backlog -= n
		case b, ok := <-read:
			if !ok || !m.onServer(b) {
				alive = false
			}
		case <-writerFailed:
			alive = false
		case <-idle:
			// Attach and the idle decision share the pool lock. A queued attach wins.
			p.mu.Lock()
			e.ctlMu.Lock()
			empty := len(e.controls) == 0
			e.ctlMu.Unlock()
			if len(m.clients) == 0 && empty {
				e.closing = true
				if p.entries[e.key] == e {
					delete(p.entries, e.key)
				}
				alive = false
			}
			p.mu.Unlock()
			idle = nil
		}
	}
	p.mu.Lock()
	e.closing = true
	if p.entries[e.key] == e {
		delete(p.entries, e.key)
	}
	p.mu.Unlock()
	// Match source's polite pooled shutdown, bounded even for a stuck server.
	m.emit(map[string]any{"jsonrpc": "2.0", "id": "otto-pool-shutdown", "method": "shutdown"})
	m.emit(map[string]any{"jsonrpc": "2.0", "method": "exit"})
	polite := time.NewTimer(2 * time.Second)
	for p.life.Err() == nil && backlog > 0 {
		var output chan []byte
		var first []byte
		if len(queue) > 0 {
			output = writes
			first = queue[0]
		}
		select {
		case output <- first:
			queue[0] = nil
			queue = queue[1:]
		case n := <-drained:
			backlog -= n
		case <-writerDone:
			backlog = 0
		case <-polite.C:
			backlog = 0
		case <-p.life.Done():
			backlog = 0
		}
	}
	polite.Stop()
	cancel()
	_ = e.io.Reader.Close()
	_ = e.io.Writer.Close()
	<-readerDone
	<-writerDone
	// Close must join the actual child. An unproved lease stays owned for retry.
	joinctx, done := context.WithTimeout(context.Background(), 8*time.Second)
	er := e.io.Close(joinctx)
	done()
	p.mu.Lock()
	e.closeErr = er
	if er == nil {
		delete(p.owners, e)
	}
	p.mu.Unlock()
	for _, c := range e.takeControls() {
		if c.out != nil {
			close(c.out)
		}
	}
	for _, c := range m.clients {
		close(c.out)
	}
}
func (p *Pool) Close(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("LSP close requires context")
	}
	p.mu.Lock()
	p.closed = true
	p.cancel()
	owners := make([]*entry, 0, len(p.owners))
	for e := range p.owners {
		owners = append(owners, e)
	}
	p.mu.Unlock()
	var failures error
	for _, e := range owners {
		select {
		case <-ctx.Done():
			return errors.Join(failures, ctx.Err())
		case <-e.done:
		}
		p.mu.Lock()
		er := e.closeErr
		p.mu.Unlock()
		if er != nil {
			er = e.io.Close(ctx)
			p.mu.Lock()
			e.closeErr = er
			if er == nil {
				delete(p.owners, e)
			}
			p.mu.Unlock()
		}
		failures = errors.Join(failures, er)
	}
	return failures
}
