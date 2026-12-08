package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/ClickHouse/ch-go"
	"github.com/google/uuid"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
)

const mapArraysProbeSQL = "SELECT count() FROM system.settings WHERE name = 'output_format_json_map_as_array_of_tuples' FORMAT TSV"

type queryOptions struct {
	Database      *string
	ID            string
	TimeoutSecs   *uint64
	Cap           *uint64
	ServerCap     bool
	httpPoolKey   string
	skipMapArrays bool
}
type connections struct {
	parser   sqlast.Parser
	http     *model.ResourceCache[*http.Client]
	native   *model.ResourceCache[*nativeSession]
	maps     *model.ResourceCache[bool]
	mu       sync.Mutex
	readonly map[string]*atomic.Bool
}

// nativeSession is a cache owner plus operation leases. Retirement removes the
// cache owner; an active operation closes its connection only after releasing
// its lease. Its context-aware semaphore prevents execution after queued cancel.
type nativeSession struct {
	client  *ch.Client
	mu      sync.Mutex
	users   int
	retired bool
	turn    chan struct{}
}

func newNativeSession(c *ch.Client) *nativeSession {
	s := &nativeSession{client: c, turn: make(chan struct{}, 1)}
	s.turn <- struct{}{}
	return s
}
func (s *nativeSession) acquire(ctx context.Context) (func(), error) {
	s.mu.Lock()
	if s.retired {
		s.mu.Unlock()
		return nil, ch.ErrClosed
	}
	s.users++
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		s.users--
		closeNow := s.retired && s.users == 0
		s.mu.Unlock()
		if closeNow {
			s.client.Close()
		}
	}
	select {
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	case <-s.turn:
	}
	if e := ctx.Err(); e != nil {
		s.turn <- struct{}{}
		release()
		return nil, e
	}
	return func() { s.turn <- struct{}{}; release() }, nil
}
func (s *nativeSession) retire() {
	s.mu.Lock()
	s.retired = true
	closeNow := s.users == 0
	s.mu.Unlock()
	if closeNow {
		s.client.Close()
	}
}
func newConnections(parser sqlast.Parser) *connections {
	return &connections{parser: parser, http: model.NewResourceCache(func(c *http.Client) { c.CloseIdleConnections() }), native: model.NewResourceCache(func(s *nativeSession) { s.retire() }), maps: model.NewResourceCache[bool](nil), readonly: map[string]*atomic.Bool{}}
}
func (c *connections) memo(key string) *atomic.Bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.readonly[key] == nil {
		c.readonly[key] = &atomic.Bool{}
	}
	return c.readonly[key]
}
func (c *connections) httpConnection(ctx context.Context, cfg model.Config, o queryOptions) (*httpConnection, error) {
	sessionKey := cfg.CacheKey()
	poolKey := o.httpPoolKey
	if poolKey == "" {
		poolKey = sessionKey
	}
	client, e := c.http.GetOrTryInit(ctx, poolKey, cfg.Lifecycle, func(*http.Client) bool { return true }, func(context.Context) (*http.Client, error) { return buildHTTPClient(cfg) })
	if e != nil {
		return nil, e
	}
	conn, e := newHTTPConnection(cfg, client, c.parser, httpOptions{Database: o.Database, QueryID: o.ID, TimeoutSecs: o.TimeoutSecs, ReadonlyRefused: c.memo(sessionKey)})
	if e != nil {
		return nil, e
	}
	if o.ServerCap {
		conn.rowCap = o.Cap
	}
	if o.skipMapArrays {
		return conn, nil
	}
	conn.mapArrays, e = c.maps.GetOrTryInit(ctx, poolKey, cfg.Lifecycle, func(bool) bool { return true }, func(ctx context.Context) (bool, error) {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		req, e := http.NewRequestWithContext(probe, http.MethodPost, conn.base, strings.NewReader(mapArraysProbeSQL))
		if e != nil {
			return false, e
		}
		req.Header = conn.headers.Clone()
		response, e := client.Do(req)
		if e != nil {
			return false, e
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return false, nil
		}
		data, e := io.ReadAll(io.LimitReader(response.Body, 3))
		return string(data) == "1\n", e
	})
	if e != nil {
		return nil, e
	}
	return conn, nil
}
func (c *connections) rows(ctx context.Context, cfg model.Config, sql string, o queryOptions) (rawRows, error) {
	run, cancel := cfg.Context(ctx)
	defer cancel()
	if e := cfg.Check(); e != nil {
		return rawRows{}, e
	}
	if transportFor(cfg) == transportHTTP {
		conn, e := c.httpConnection(run, cfg, o)
		if e != nil {
			return rawRows{}, e
		}
		if o.Cap != nil {
			return conn.queryCapped(run, sql, *o.Cap)
		}
		return conn.queryJSON(run, sql)
	}
	return c.nativeRows(run, cfg, sql, o)
}
func (c *connections) text(ctx context.Context, cfg model.Config, sql string, o queryOptions) (string, error) {
	run, cancel := cfg.Context(ctx)
	defer cancel()
	if e := cfg.Check(); e != nil {
		return "", e
	}
	if transportFor(cfg) == transportHTTP {
		conn, e := c.httpConnection(run, cfg, o)
		if e != nil {
			return "", e
		}
		return conn.queryRaw(run, sql)
	}
	rows, e := c.nativeRows(run, cfg, sql, o)
	if e != nil {
		return "", e
	}
	if len(rows.Data) == 0 || len(rows.Data[0]) == 0 {
		return "", nil
	}
	if rows.Data[0][0] == nil {
		return "", nil
	}
	if s, ok := rows.Data[0][0].(string); ok {
		return s, nil
	}
	data, e := json.Marshal(rows.Data[0][0])
	return string(data), e
}
func sameString(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
func (c *connections) nativeRows(ctx context.Context, cfg model.Config, sql string, o queryOptions) (rows rawRows, err error) {
	id := o.ID
	if id == "" {
		id = uuid.NewString()
	}
	seconds := defaultMaxExecutionSecs
	if o.TimeoutSecs != nil {
		seconds = *o.TimeoutSecs
	}
	run, cancel := context.WithTimeout(ctx, durationSeconds(seconds))
	defer cancel()
	// The source outer timeout includes dial and session configuration as well
	// as row streaming. Apply its control/error mapping to every early return.
	defer func() {
		if ctx.Err() == nil && errors.Is(run.Err(), context.DeadlineExceeded) {
			_ = c.killNative(cfg, id)
			rows = rawRows{}
			err = fmt.Errorf("clickhouse: native query timed out after %ds", seconds)
		}
	}()
	standalone := cfg.ParamString("__ch_session") == nil
	operationOwned := standalone || boolParam(cfg, "__read_only_execution") || o.Database != nil && !sameString(o.Database, cfg.Database)
	var client *ch.Client
	if operationOwned {
		scoped := cfg
		if o.Database != nil {
			scoped.Database = o.Database
		}
		var e error
		client, e = nativeConnect(run, scoped)
		if e != nil {
			return rawRows{}, e
		}
		defer client.Close()
	} else {
		for {
			session, e := c.native.GetOrTryInit(run, cfg.CacheKey(), cfg.Lifecycle, func(s *nativeSession) bool { return !s.client.IsClosed() }, func(ctx context.Context) (*nativeSession, error) {
				client, e := nativeConnect(ctx, cfg)
				if e != nil {
					return nil, e
				}
				return newNativeSession(client), nil
			})
			if e != nil {
				return rawRows{}, e
			}
			release, e := session.acquire(run)
			if errors.Is(e, ch.ErrClosed) {
				if e = run.Err(); e != nil {
					return rawRows{}, e
				}
				continue
			}
			if e != nil {
				return rawRows{}, e
			}
			defer release()
			client = session.client
			break
		}
	}
	rows, e := nativeQuery(run, client, "/* otto-query:"+id+" */\n"+sql, o.Cap)
	if e == nil && rows.Partial {
		c.killNative(cfg, id)
	}
	return rows, e
}
func (c *connections) killNative(cfg model.Config, id string) error {
	run, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	control := cfg
	control.Params = map[string]json.RawMessage{}
	for k, v := range cfg.Params {
		if k != "__read_only_execution" {
			control.Params[k] = v
		}
	}
	client, e := nativeConnect(run, control)
	if e != nil {
		return e
	}
	defer client.Close()
	e = client.Do(run, ch.Query{AuxiliaryResult: newNativeResult(nil), Body: "KILL QUERY WHERE startsWith(query, '" + escape("/* otto-query:"+id+" */") + "') AND user = currentUser() ASYNC"})
	if errors.Is(run.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("clickhouse: native cancellation timed out")
	}
	return e
}
func (c *connections) close(key string) {
	if client, ok := c.http.Remove(key); ok {
		client.CloseIdleConnections()
	}
	if session, ok := c.native.Remove(key); ok {
		session.retire()
	}
	c.maps.Remove(key)
	c.mu.Lock()
	delete(c.readonly, key)
	c.mu.Unlock()
}
func (c *connections) detach(key string) *connections {
	captured := newConnections(c.parser)
	for _, entry := range c.http.TakeWhere(func(k string) bool { return k == key }) {
		captured.http.InsertReady(entry.Key, entry.Value)
	}
	for _, entry := range c.native.TakeWhere(func(k string) bool { return k == key }) {
		captured.native.InsertReady(entry.Key, entry.Value)
	}
	c.maps.Remove(key)
	return captured
}
func (c *connections) evict(idle time.Duration) int {
	httpEntries := c.http.TakeIdle(idle)
	nativeEntries := c.native.TakeIdle(idle)
	for _, entry := range httpEntries {
		entry.Value.CloseIdleConnections()
		c.maps.Remove(entry.Key)
		c.mu.Lock()
		delete(c.readonly, entry.Key)
		c.mu.Unlock()
	}
	for _, entry := range nativeEntries {
		entry.Value.retire()
	}
	return len(httpEntries) + len(nativeEntries)
}
