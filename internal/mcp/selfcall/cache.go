// Package selfcall owns the source self-call credential cache. Auth.Repo is
// the sole durable token authority; this cache holds borrowed raw credentials
// only in memory and never changes the effective user or session class.
package selfcall

import (
	"context"
	"errors"
	"log/slog"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
	"sync"
	"time"
)

const TokenReuse = time.Minute
const LabelExec = "mcp-otto-exec"
const LabelRefs = "mcp-otto-refs"

type Options struct {
	Store  *state.Store
	Auth   *auth.Repo
	Now    func() time.Time
	Logger *slog.Logger
}
type key struct {
	base, user, purpose, session string
	bound                        bool
}
type entry struct {
	token, rowID      string
	minted            time.Time
	holders           int
	retired, revoking bool
}

// One Cache is shared by the daemon's execution and reference consumers for
// its state pool. The base URL remains in each key, as in source self_call.rs.
type Cache struct {
	options                          Options
	ctx                              context.Context
	cancel                           context.CancelFunc
	mu                               sync.Mutex
	live                             map[key]*entry
	retiring                         map[*entry]bool
	closed                           bool
	sweepOnce, closeOnce             sync.Once
	admissions, holders, revocations sync.WaitGroup
}

func New(parent context.Context, options Options) (*Cache, error) {
	if parent == nil || options.Store == nil || options.Auth == nil {
		return nil, errors.New("self-call cache requires daemon lifetime, actual state and auth authority")
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(parent)
	return &Cache{options: options, ctx: ctx, cancel: cancel, live: map[key]*entry{}, retiring: map[*entry]bool{}}, nil
}

type Lease struct {
	cache *Cache
	entry *entry
	once  sync.Once
}

func (l *Lease) Token() string {
	if l == nil || l.entry == nil {
		return ""
	}
	return l.entry.token
}
func (l *Lease) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		c := l.cache
		c.mu.Lock()
		l.entry.holders--
		if l.entry.retired && l.entry.holders == 0 {
			c.revokeLocked(l.entry)
		}
		c.mu.Unlock()
		c.holders.Done()
	})
}
func (c *Cache) revokeLocked(e *entry) {
	if e.revoking {
		return
	}
	e.revoking = true
	delete(c.retiring, e)
	c.revocations.Add(1)
	go func() {
		defer c.revocations.Done()
		if err := c.options.Auth.Revoke(context.Background(), e.token); err != nil {
			c.options.Logger.Warn("revoke retired self-call credential", "error", err)
		}
	}()
}
func (c *Cache) retireLocked(e *entry) {
	e.retired = true
	if e.holders == 0 {
		c.revokeLocked(e)
	} else {
		c.retiring[e] = true
	}
}
func (c *Cache) holdLocked(e *entry) *Lease {
	e.holders++
	c.holders.Add(1)
	return &Lease{cache: c, entry: e}
}
func (c *Cache) Lease(caller context.Context, base, user, purpose string, session *string) (*Lease, error) {
	if caller == nil {
		return nil, errors.New("self-call lease requires context")
	}
	if err := c.ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, core.Error{Kind: core.Conflict, Detail: "self-call cache is closed"}
	}
	c.admissions.Add(1)
	c.mu.Unlock()
	defer c.admissions.Done()
	ctx, cancel := context.WithCancel(caller)
	stop := context.AfterFunc(c.ctx, cancel)
	defer func() { stop(); cancel() }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Serialize the first-use sweep before any concurrent mint. Only these exact
	// source labels are ours; ordinary API/session credentials are untouched.
	c.sweepOnce.Do(func() {
		_, _ = c.options.Store.Writer.ExecContext(ctx, `DELETE FROM auth_sessions WHERE kind='api' AND label IN (?,?)`, LabelExec, LabelRefs)
	})
	k := key{base: base, user: user, purpose: purpose, bound: session != nil}
	if session != nil {
		k.session = *session
	}
	if session != nil {
		c.mu.Lock()
		cached := c.live[k]
		var rowID string
		if cached != nil && c.options.Now().Sub(cached.minted) < TokenReuse {
			rowID = cached.rowID
		}
		c.mu.Unlock()
		if rowID != "" {
			var alive bool
			err := c.options.Store.Reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM auth_sessions WHERE id=? AND revoked=0)`, rowID).Scan(&alive)
			if err != nil || !alive {
				c.mu.Lock()
				if old := c.live[k]; old != nil && old.rowID == rowID {
					delete(c.live, k)
					old.retired = true
					if old.holders > 0 {
						c.retiring[old] = true
					}
				}
				c.mu.Unlock()
			}
		}
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, core.Error{Kind: core.Conflict, Detail: "self-call cache is closed"}
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if fresh := c.live[k]; fresh != nil && c.options.Now().Sub(fresh.minted) < TokenReuse {
		lease := c.holdLocked(fresh)
		c.mu.Unlock()
		return lease, nil
	}
	c.mu.Unlock()
	var token string
	var info auth.APITokenInfo
	var err error
	if session != nil {
		token, info, err = c.options.Auth.IssueSessionAPITokenLabeled(ctx, user, *session, purpose)
	} else {
		token, info, err = c.options.Auth.IssueAPIToken(ctx, user, &purpose)
	}
	if err != nil {
		return nil, err
	}
	fresh := &entry{token: token, rowID: info.ID, minted: c.options.Now()}
	c.mu.Lock()
	if c.closed || ctx.Err() != nil {
		c.retireLocked(fresh)
		c.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, core.Error{Kind: core.Conflict, Detail: "self-call cache is closed"}
	}
	if old := c.live[k]; old != nil {
		c.retireLocked(old)
	}
	c.live[k] = fresh
	lease := c.holdLocked(fresh)
	c.mu.Unlock()
	return lease, nil
}

// Close stops admission, preserves already borrowed credentials until their
// holders release them, and joins owned revocations before state is closed.
func (c *Cache) Close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.cancel()
		c.mu.Unlock()
		c.admissions.Wait()
		c.mu.Lock()
		for k, e := range c.live {
			delete(c.live, k)
			c.retireLocked(e)
		}
		c.mu.Unlock()
		c.holders.Wait()
		c.revocations.Wait()
	})
}

// Lifetime observes daemon cancellation without exposing its cancel authority.
// Borrowing HTTP consumers use it to finish active work before token lease drain.
func (c *Cache) Lifetime() context.Context { return c.ctx }
