package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"time"

	native "github.com/go-sql-driver/mysql"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

// Pool creation uses source-equivalent setup on EVERY newly connected session,
// including replacement sessions. It does not mistake a one-time Ping for setup.
type setupConnector struct {
	base    driver.Connector
	tz      string
	skipApp bool
}

func (c setupConnector) Driver() driver.Driver { return c.base.Driver() }
func (c setupConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, e := c.base.Connect(ctx)
	if e != nil {
		return nil, e
	}
	exec, ok := conn.(driver.ExecerContext)
	if !ok {
		conn.Close()
		return nil, errors.New("MySQL client lacks context-aware native execution")
	}
	// These are sqlx's connect defaults, distinct from the app's best-effort
	// after_connect hook. Failure here must prevent session publication.
	_, e = exec.ExecContext(ctx, "SET sql_mode=(SELECT CONCAT(@@sql_mode, ',PIPES_AS_CONCAT,NO_ENGINE_SUBSTITUTION')),time_zone='+00:00',NAMES utf8mb4;", nil)
	if e != nil {
		conn.Close()
		return nil, e
	}
	if !c.skipApp {
		if _, e = exec.ExecContext(ctx, connectSetupSQL(c.tz), nil); e != nil {
			for _, q := range connectSetupFallbackSQL(c.tz) {
				_, _ = exec.ExecContext(ctx, q, nil)
			}
		}
	}
	if e = ctx.Err(); e != nil {
		conn.Close()
		return nil, e
	}
	return conn, nil
}

// poolOwner models the source Arc ownership: cache eviction releases one
// reference, while an operation's captured lease keeps its sessions alive.
type poolOwner struct {
	mu             sync.Mutex
	db             *sql.DB
	config         *native.Config
	connector      driver.Connector
	tz             string
	refs           int
	cached, closed bool
}

func newPoolOwner(db *sql.DB) *poolOwner { return &poolOwner{db: db, refs: 1, cached: true} }
func (o *poolOwner) pin() *poolLease {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.cached || o.closed {
		return nil
	}
	o.refs++
	return &poolLease{DB: o.db, owner: o}
}
func (o *poolOwner) drop(cache, force bool) {
	o.mu.Lock()
	if cache {
		if o.cached {
			o.cached = false
			o.refs--
		}
	} else {
		o.refs--
	}
	closeNow := !o.closed && (force || o.refs == 0)
	if closeNow {
		o.closed = true
	}
	o.mu.Unlock()
	if closeNow {
		_ = o.db.Close()
	}
}

type poolLease struct {
	DB    *sql.DB
	owner *poolOwner
	once  sync.Once
}

func (l *poolLease) Close() {
	if l != nil {
		l.once.Do(func() { l.owner.drop(false, false) })
	}
}

type poolManager struct {
	pools *model.ResourceCache[*poolOwner]
}

func newPoolManager() *poolManager {
	return &poolManager{pools: model.NewResourceCache(func(o *poolOwner) { o.drop(true, false) })}
}
func (p *poolManager) owner(ctx context.Context, c model.Config) (*poolOwner, error) {
	return p.pools.GetOrTryInit(ctx, c.CacheKey(), c.Lifecycle, nil, func(run context.Context) (*poolOwner, error) {
		cfg, e := buildClientConfig(c)
		if e != nil {
			return nil, e
		}
		connector, e := native.NewConnector(cfg)
		if e != nil {
			return nil, e
		}
		db := sql.OpenDB(setupConnector{base: connector, tz: mysqlSessionTZ(c)})
		db.SetMaxOpenConns(6)
		db.SetMaxIdleConns(6)
		db.SetConnMaxIdleTime(300 * time.Second)
		db.SetConnMaxLifetime(30 * time.Minute)
		connect, cancel := context.WithTimeout(run, 10*time.Second)
		defer cancel()
		if e = db.PingContext(connect); e != nil {
			db.Close()
			return nil, upstream(e)
		}
		o := newPoolOwner(db)
		o.config = cfg.Clone()
		o.connector = connector
		o.tz = mysqlSessionTZ(c)
		return o, nil
	})
}

// pool is a private fixture/introspection peek; production operations acquire a
// lease so dropping cache ownership cannot prematurely close a held pool.
func (p *poolManager) pool(ctx context.Context, c model.Config) (*sql.DB, error) {
	o, e := p.owner(ctx, c)
	if e != nil {
		return nil, e
	}
	return o.db, nil
}
func (p *poolManager) lease(ctx context.Context, c model.Config) (*poolLease, error) {
	for {
		o, e := p.owner(ctx, c)
		if e != nil {
			return nil, e
		}
		if lease := o.pin(); lease != nil {
			return lease, nil
		}
		if e = c.Check(); e != nil {
			return nil, e
		}
		if e = ctx.Err(); e != nil {
			return nil, e
		}
	}
}
func (p *poolManager) detach(key string) *poolManager {
	captured := newPoolManager()
	for _, e := range p.pools.TakeWhere(func(k string) bool { return k == key }) {
		captured.pools.InsertReady(e.Key, e.Value)
	}
	return captured
}
func (p *poolManager) evictIdle(idle time.Duration) int {
	entries := p.pools.TakeIdle(idle)
	for _, e := range entries {
		e.Value.drop(true, false)
	}
	return len(entries)
}
func (p *poolManager) Test(ctx context.Context, c model.Config) (model.TestResult, error) {
	ctx, cancel := c.Context(ctx)
	defer cancel()
	start := time.Now()
	lease, e := p.lease(ctx, c)
	if e != nil {
		return model.TestResult{Message: e.Error()}, nil
	}
	defer lease.Close()
	conn, e := acquireConn(ctx, lease, 10*time.Second)
	if e != nil {
		return model.TestResult{Message: e.Error()}, nil
	}
	defer conn.Close()
	var version string
	e = conn.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version)
	if e != nil {
		return model.TestResult{Message: e.Error()}, nil
	}
	ms := uint64(time.Since(start) / time.Millisecond)
	return model.TestResult{OK: true, LatencyMS: &ms, Message: "ok", ServerVersion: &version}, nil
}
func (p *poolManager) Close(_ context.Context, key string) {
	for _, entry := range p.pools.TakeWhere(func(k string) bool { return k == key }) {
		entry.Value.drop(true, true)
	}
}
