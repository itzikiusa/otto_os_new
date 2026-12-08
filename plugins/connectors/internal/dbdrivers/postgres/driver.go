// Package postgres implements the native PostgreSQL DB Explorer engine.
package postgres

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/completion"
	dbformat "github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/format"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// nativePool holds cache ownership separately from operation references.
// Eviction releases only its cache reference; a captured operation can still
// acquire sessions, just as source sqlx::PgPool clones retain an Arc.
type nativePool struct {
	pool   *pgxpool.Pool
	closed atomic.Bool
	mu     sync.Mutex
	cached bool
	refs   int
}

func newNativePool(pool *pgxpool.Pool) *nativePool {
	return &nativePool{pool: pool, cached: true, refs: 1}
}
func (p *nativePool) close() {
	if p != nil && p.closed.CompareAndSwap(false, true) {
		p.pool.Close()
	}
}

type poolRef struct {
	*nativePool
	once sync.Once
}

func (p *nativePool) pin() *poolRef {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.cached || p.closed.Load() {
		return nil
	}
	p.refs++
	return &poolRef{nativePool: p}
}
func (p *nativePool) dropCache(force bool) {
	p.mu.Lock()
	if p.cached {
		p.cached = false
		p.refs--
	}
	closeNow := force || p.refs == 0
	p.mu.Unlock()
	if closeNow {
		p.close()
	}
}
func (p *poolRef) release() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		p.mu.Lock()
		p.refs--
		closeNow := p.refs == 0
		p.mu.Unlock()
		if closeNow {
			p.close()
		}
	})
}

type Driver struct {
	pools       *model.ResourceCache[*nativePool]
	completions *completion.Cache
	parser      sqlast.Parser
	poolConfig  func(dbconfig.ResolvedConfig) (*pgxpool.Config, error)
}

func New(parser sqlast.Parser) (*Driver, error) {
	if parser == nil {
		return nil, errors.New("PostgreSQL driver requires the pinned SQL parser")
	}
	return newDriver(parser), nil
}

func newDriver(parser sqlast.Parser) *Driver {
	return &Driver{
		pools:       model.NewResourceCache(func(p *nativePool) { p.dropCache(false) }),
		completions: completion.NewCache(),
		parser:      parser,
		poolConfig:  configForPool,
	}
}
func (d *Driver) Engine() model.Engine { return model.Postgres }
func (d *Driver) Capabilities() model.Capabilities {
	return model.Capabilities{Engine: model.Postgres, SQL: true, Joins: true, Transactions: false, MultiStatement: true, Cancel: true, Explain: true, DefaultPort: 5432, SchemaLevels: []string{"Schema", "Table", "Column"}, QueryLanguage: "sql"}
}

func upstream(err error) error {
	if err == nil {
		return nil
	}
	var native *pgconn.PgError
	if errors.As(err, &native) {
		var detail, hint *string
		var position *uint64
		if native.Detail != "" {
			detail = &native.Detail
		}
		if native.Hint != "" {
			hint = &native.Hint
		}
		if native.Position > 0 {
			p := uint64(native.Position)
			position = &p
		}
		return core.Error{Kind: core.Upstream, Detail: dbformat.PGMessage(native.Message, detail, hint, native.Code, position)}
	}
	return core.Error{Kind: core.Upstream, Detail: err.Error()}
}
func invalid(message string) error { return core.Error{Kind: core.Invalid, Detail: message} }

func (d *Driver) pool(ctx context.Context, cfg model.Config) (*poolRef, error) {
	for {
		owner, e := d.pools.GetOrTryInit(ctx, cfg.CacheKey(), cfg.Lifecycle, func(p *nativePool) bool { return !p.closed.Load() }, func(ctx context.Context) (*nativePool, error) {
			options, err := d.poolConfig(cfg.ResolvedConfig)
			if err != nil {
				return nil, upstream(err)
			}
			pool, err := pgxpool.NewWithConfig(ctx, options)
			if err != nil {
				return nil, upstream(err)
			}
			acquire, cancel := context.WithTimeout(ctx, acquireTimeout)
			defer cancel()
			conn, err := pool.Acquire(acquire)
			if err != nil {
				pool.Close()
				return nil, upstream(err)
			}
			conn.Release()
			return newNativePool(pool), nil
		})
		if e != nil {
			return nil, e
		}
		if ref := owner.pin(); ref != nil {
			return ref, nil
		}
		if e = cfg.Check(); e != nil {
			return nil, e
		}
		if e = ctx.Err(); e != nil {
			return nil, e
		}
	}
}
func (d *Driver) query(ctx context.Context, cfg model.Config, sql string, args []any, visit func(pgx.Rows) error) error {
	if err := cfg.Check(); err != nil {
		return err
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	pool, err := d.pool(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.release()
	conn, err := acquire(ctx, pool)
	if err != nil {
		return err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return upstream(err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := visit(rows); err != nil {
			return upstream(err)
		}
	}
	if err := rows.Err(); err != nil {
		return upstream(err)
	}
	return cfg.Check()
}

func (d *Driver) Test(ctx context.Context, cfg model.Config) (model.TestResult, error) {
	started := time.Now()
	rows, err := d.catalogRows(ctx, cfg, sqlVersion)
	if err == nil && (len(rows) == 0 || len(rows[0]) != 1 || rows[0][0] == nil) {
		err = upstream(pgx.ErrNoRows)
	}
	if err != nil {
		return model.TestResult{OK: false, Message: err.Error()}, nil
	}
	version := string(rows[0][0])
	ms := uint64(time.Since(started) / time.Millisecond)
	return model.TestResult{OK: true, LatencyMS: &ms, Message: "ok", ServerVersion: &version}, nil
}

func (d *Driver) scalar(ctx context.Context, cfg model.Config, sql string, args []any, dest ...any) error {
	found := false
	err := d.query(ctx, cfg, sql, args, func(rows pgx.Rows) error {
		if found {
			return nil
		}
		found = true
		return rows.Scan(dest...)
	})
	if err != nil {
		return err
	}
	if !found {
		return upstream(pgx.ErrNoRows)
	}
	return nil
}

func (d *Driver) Close(ctx context.Context, key string) {
	if pool, ok := d.pools.Remove(key); ok {
		pool.dropCache(true)
	}
	d.completions.Invalidate(key)
}
func (d *Driver) EvictIdle(ctx context.Context, idle time.Duration) int {
	d.completions.Sweep()
	entries := d.pools.TakeIdle(idle)
	for _, entry := range entries {
		entry.Value.dropCache(false)
	}
	return len(entries)
}

func acquire(ctx context.Context, pool *poolRef) (*pgxpool.Conn, error) {
	wait, cancel := context.WithTimeout(ctx, acquireTimeout)
	defer cancel()
	conn, err := pool.pool.Acquire(wait)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, upstream(errors.New("connection busy: all 4 sessions to this server are in use (waited 10s); stop a running query or retry"))
		}
		return nil, upstream(err)
	}
	return conn, nil
}

func (d *Driver) Detach(key string) model.Driver {
	d.completions.Invalidate(key)
	captured, e := New(d.parser)
	if e != nil {
		return nil
	}
	if old, ok := d.pools.Remove(key); ok {
		captured.pools.InsertReady(key, old)
	}
	return captured
}
