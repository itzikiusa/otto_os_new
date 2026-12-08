// Package filecache shares bounded on-disk folds across transcript consumers.
// Snapshot trees are immutable after publication, like the source Arc<Snapshot>.
package filecache

import (
	"context"
	"fmt"
	"os"
	"otto/internal/core"
	"otto/internal/transcript"
	"reflect"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const (
	MaxEntries    = 32
	MaxBytes      = 128 << 20
	MaxEntryBytes = 32 << 20
	MaxWaiters    = 8
	MaxPending    = 8
	Idle          = 120 * time.Second
	SweepEvery    = 60 * time.Second
)

// Workers is shared by cached folds and initial live folds. A canceled waiter
// never releases a worker which still owns a running filesystem fold.
var workers = make(chan struct{}, 2)

func WithWorker(build func() error) error {
	workers <- struct{}{}
	defer func() { <-workers }()
	return build()
}

type Key struct {
	Root, Path string
	Provider   transcript.Provider
	Sub        string
}
type Snapshot struct {
	Folded    transcript.Folded
	Subagents []transcript.SubagentMeta
}

// Charge is conservative retained payload accounting, not process RSS. Go
// strings have no observable allocation capacity; their retained length is used.
func (s *Snapshot) Charge() uint64 {
	var n uint64
	add := func(v any) {
		n += uint64(len(transcript.SourceJSON(v)))
	}
	for _, t := range s.Folded.Turns {
		add(t.Turn)
	}
	add(s.Folded.Artifacts)
	add(s.Subagents)
	for _, p := range []*string{s.Folded.SessionID, s.Folded.Title, s.Folded.CWD, s.Folded.Model, s.Folded.FirstPrompt, s.Folded.FirstTS, s.Folded.LastTS} {
		if p != nil {
			n += uint64(len(*p))
		}
	}
	return n*2 + uint64(len(s.Folded.Turns))*uint64(unsafe.Sizeof(transcript.FoldedTurn{})) + 4096
}

type entry struct {
	stamp   stamp
	value   *Snapshot
	bytes   uint64
	touched time.Time
	done    chan struct{}
	waiters int
	result  *Snapshot
	err     error
}
type Cache struct {
	mu      sync.Mutex
	entries map[Key]*entry
	now     func() time.Time
	cancel  context.CancelFunc
	once    sync.Once
	closed  bool
	workers sync.WaitGroup
}

func New(parent context.Context) *Cache {
	ctx, cancel := context.WithCancel(parent)
	c := &Cache{entries: map[Key]*entry{}, now: time.Now, cancel: cancel}
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		tick := time.NewTicker(SweepEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				c.closeAdmission()
				return
			case <-tick.C:
				c.Sweep()
			}
		}
	}()
	return c
}

// closeAdmission is also called by the janitor, which must not join itself.
func (c *Cache) closeAdmission() {
	c.once.Do(func() { c.cancel(); c.mu.Lock(); c.closed = true; c.entries = map[Key]*entry{}; c.mu.Unlock() })
}

// Close strengthens the source detached-worker lifecycle: it closes admission
// then joins already-admitted folds and the janitor before host teardown.
func (c *Cache) Close() { c.closeAdmission(); c.workers.Wait() }
func busy() error       { return core.Error{Kind: core.Conflict, Detail: "transcript busy; retry shortly"} }
func (c *Cache) sweepLocked() int {
	n := 0
	for k, e := range c.entries {
		if e.done == nil && c.now().Sub(e.touched) >= Idle {
			delete(c.entries, k)
			n++
		}
	}
	if len(c.entries) == 0 {
		c.entries = map[Key]*entry{}
	}
	return n
}
func (c *Cache) Sweep() int { c.mu.Lock(); defer c.mu.Unlock(); return c.sweepLocked() }
func (c *Cache) Get(ctx context.Context, k Key, build func() (*Snapshot, error)) (*Snapshot, error) {
	s, err := k.stamp()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, context.Canceled
	}
	c.sweepLocked()
	e := c.entries[k]
	if e != nil && e.done == nil && reflect.DeepEqual(e.stamp, s) {
		e.touched = c.now()
		v := e.value
		c.mu.Unlock()
		return v, nil
	}
	if e != nil && e.done != nil {
		if !s.appendedTo(e.stamp) || e.waiters >= MaxWaiters {
			c.mu.Unlock()
			return nil, busy()
		}
		e.waiters++
	} else {
		pending := 0
		for _, v := range c.entries {
			if v.done != nil {
				pending++
			}
		}
		if pending >= MaxPending {
			c.mu.Unlock()
			return nil, busy()
		}
		e = &entry{stamp: s, done: make(chan struct{}), waiters: 1}
		c.entries[k] = e
		c.workers.Add(1)
		go c.run(k, e, build)
	}
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		c.mu.Lock()
		e.waiters--
		c.mu.Unlock()
		return nil, ctx.Err()
	case <-e.done:
		c.mu.Lock()
		e.waiters--
		v, err := e.result, e.err
		c.mu.Unlock()
		return v, err
	}
}
func (c *Cache) run(k Key, e *entry, build func() (*Snapshot, error)) {
	defer c.workers.Done()
	var value *Snapshot
	var current bool
	err := WithWorker(func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				err = core.Error{Kind: core.Internal, Detail: fmt.Sprintf("transcript fold task: %v", p)}
			}
		}()
		before, err := k.stamp()
		if err != nil {
			return err
		}
		if !before.appendedTo(e.stamp) {
			return busy()
		}
		value, err = build()
		if err != nil {
			return err
		}
		if value == nil {
			return core.Error{Kind: core.Internal, Detail: "transcript fold ended without a result"}
		}
		after, err := k.stamp()
		if err != nil {
			return err
		}
		if !after.appendedTo(e.stamp) {
			return busy()
		}
		current = reflect.DeepEqual(after, e.stamp)
		return nil
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, k)
	if err != nil {
		if strings.Contains(err.Error(), "transcript busy") {
			e.err = busy()
		} else {
			e.err = core.Error{Kind: core.Internal, Detail: err.Error()}
		}
	} else {
		e.result = value
		if charge := value.Charge(); !c.closed && current && charge <= MaxEntryBytes {
			c.entries[k] = &entry{stamp: e.stamp, value: value, bytes: charge, touched: c.now()}
			c.evictLocked()
		}
	}
	close(e.done)
}
func (c *Cache) evictLocked() {
	for {
		var count int
		var bytes uint64
		var oldest Key
		var when time.Time
		for k, e := range c.entries {
			if e.done != nil {
				continue
			}
			count++
			bytes += e.bytes
			if when.IsZero() || e.touched.Before(when) {
				oldest, when = k, e.touched
			}
		}
		if count <= MaxEntries && bytes <= MaxBytes {
			return
		}
		delete(c.entries, oldest)
	}
}

type fileStamp struct {
	Bytes         int64
	Modified      time.Time
	Device, Inode uint64
	CTime, Nanos  int64
}
type sideStamp struct {
	Path  string
	Stamp fileStamp
}
type stamp struct {
	Target   fileStamp
	Sidecars []sideStamp
}

func (s stamp) appendedTo(old stamp) bool {
	return sameFile(s.Target, old.Target) && s.Target.Bytes >= old.Target.Bytes
}
func metadataError(err error) error {
	if os.IsNotExist(err) {
		return core.Error{Kind: core.NotFound, Detail: "transcript file"}
	}
	return core.Error{Kind: core.Internal, Detail: "transcript metadata: " + err.Error()}
}
func readStamp(path string) (fileStamp, error) {
	m, e := os.Stat(path)
	if e != nil {
		return fileStamp{}, metadataError(e)
	}
	if !m.Mode().IsRegular() {
		return fileStamp{}, core.Error{Kind: core.Invalid, Detail: "transcript is not a regular file"}
	}
	s := fileStamp{Bytes: m.Size(), Modified: m.ModTime()}
	setIdentity(&s, m)
	return s, nil
}
func (k Key) stamp() (stamp, error) {
	path := k.Path
	if k.Sub != "" {
		p := transcript.SubagentPath(path, k.Sub)
		if p == nil {
			return stamp{}, core.Error{Kind: core.Invalid, Detail: "bad subagent id"}
		}
		path = *p
	}
	target, e := readStamp(path)
	if e != nil {
		return stamp{}, e
	}
	s := stamp{Target: target}
	if k.Sub == "" && k.Provider == transcript.ProviderClaude {
		if dir := transcript.SubagentsDir(k.Path); dir != nil {
			entries, e := os.ReadDir(*dir)
			if e != nil && !os.IsNotExist(e) {
				return stamp{}, metadataError(e)
			}
			for _, v := range entries {
				if !strings.HasSuffix(v.Name(), ".meta.json") {
					continue
				}
				path := transcript.JoinPath(*dir, v.Name())
				fs, e := readStamp(path)
				if e != nil {
					return stamp{}, e
				}
				s.Sidecars = append(s.Sidecars, sideStamp{path, fs})
			}
		}
	}
	return s, nil
}
