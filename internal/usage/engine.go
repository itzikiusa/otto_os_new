package usage

import (
	"context"
	"encoding/json"
	"log/slog"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type EngineOptions struct {
	Locate       func(*string) (string, error)
	ClickHouse   ClickHouseOptions
	IdleCheck    time.Duration
	IdleAfter    time.Duration
	Now          func() time.Time
	Writer       WriterOptions
	CCUsage      *CCUsageOptions
	ReportRollup ReportRollupFunc
	Installer    *InstallOptions
	ManagedState ManagedState
}

// Engine owns the shared store. Construction is asynchronous; availability only
// follows real schema initialization. Recording/journal/report layers are added
// independently; these raw sink methods never manufacture an offline success.
type Engine struct {
	selectedArtifact artifactSelection
	managedState     ManagedState // serialized with reinit/install adoption
	ctx              context.Context
	cancel           context.CancelFunc
	wg               sync.WaitGroup
	reinit           sync.Mutex
	install          sync.Mutex
	actions          actionOwnership
	mu               sync.RWMutex
	config           Config
	dir, bin         string
	ch               *ClickHouse
	writer           *legacyWriter
	metrics          metricsBuffer
	woke             chan struct{}
	lastError        error
	ready            chan struct{}
	options          EngineOptions
	heal             chan struct{}
	idleChanged      chan struct{}
	idleAfter        time.Duration
	closed           bool
	closeOnce        sync.Once
	ingestion        ingestionState
	counters         usageCounters
	reports          reportsState
	disk             diskState
	maintenance      *maintenanceJob
	tailer           tailerOwnership
	runtime          runtimeOwnership
	closing          bool
}

func StartEngine(ctx context.Context, config Config, dir string, o EngineOptions) *Engine {
	config = cloneConfig(config)
	if o.Locate == nil {
		o.Locate = LocateClickHouse
	}
	if o.IdleCheck <= 0 {
		o.IdleCheck = time.Minute
	}
	if o.IdleAfter <= 0 {
		o.IdleAfter = 15 * time.Minute
	}
	ctx, cancel := context.WithCancel(ctx)
	e := &Engine{ctx: ctx, cancel: cancel, config: config, dir: dir, options: o, managedState: o.ManagedState, ready: make(chan struct{}), heal: make(chan struct{}, 1), idleChanged: make(chan struct{}, 1), woke: make(chan struct{}, 1), idleAfter: o.IdleAfter}
	e.wg.Add(5)
	go func() { defer e.wg.Done(); _ = e.Reinit(ctx, config); close(e.ready) }()
	go func() {
		defer e.wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-e.heal:
				_ = e.Reinit(ctx, e.Config())
			}
		}
	}()
	go e.idleLoop()
	go e.ingestionLoop()
	go e.wakeLoop()
	return e
}
func (e *Engine) Config() Config {
	e.mu.RLock()
	defer e.mu.RUnlock()
	c := e.config
	if c.ClickHousePath != nil {
		s := *c.ClickHousePath
		c.ClickHousePath = &s
	}
	return c
}
func (e *Engine) ClickHouse() *ClickHouse { e.mu.RLock(); defer e.mu.RUnlock(); return e.ch }
func (e *Engine) Available() bool         { return e.ClickHouse() != nil }
func (e *Engine) WaitReady(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-e.ready:
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.ch != nil {
		return nil
	}
	if e.lastError != nil {
		return e.lastError
	}
	return offline()
}
func offline() error { return core.Error{Kind: core.Upstream, Detail: "usage engine offline"} }
func (e *Engine) Reinit(ctx context.Context, config Config) error {
	config = cloneConfig(config)
	e.reinit.Lock()
	defer e.reinit.Unlock()
	e.mu.RLock()
	closed := e.closed || e.closing
	e.mu.RUnlock()
	if closed {
		return offline()
	}
	e.stopMaintenance()
	var bin string
	var err error
	dataDir := filepath.Join(e.dir, "clickhouse")
	explicitManaged := ""
	if config.ClickHousePath != nil {
		requested := strings.TrimSpace(*config.ClickHousePath)
		if isManagedRuntimePath(e.dir, requested) {
			explicitManaged = requested
		}
	}
	if explicitManaged != "" {
		// A committed managed choice is authoritative. Validate that exact
		// artifact BEFORE default Locate can substitute PATH/HOME/Homebrew.
		bin = explicitManaged
		dataDir, err = e.analyticsDirectory(ctx, bin)
	} else {
		bin, err = e.options.Locate(config.ClickHousePath)
		if err == nil && bin != "" && (config.Enabled || isManagedRuntimePath(e.dir, bin)) {
			dataDir, err = e.analyticsDirectory(ctx, bin)
		}
	}
	if err != nil && isManagedRuntimePath(e.dir, bin) {
		e.selectedArtifact.publish("", err)
	} else {
		e.selectedArtifact.publish(bin, err)
	}
	e.mu.Lock()
	old := e.ch
	oldWriter := e.writer
	e.writer = nil
	e.ch = nil
	e.mu.Unlock()
	if oldWriter != nil {
		oldWriter.stop(ctx)
	}
	if old != nil {
		_ = old.Close()
	}
	var ch *ClickHouse
	if err == nil && config.Enabled && bin != "" {
		ch, err = StartClickHouse(ctx, bin, dataDir, e.options.ClickHouse)
		if err == nil {
			if err = ch.Exec(ctx, SchemaSQL(config.RetentionDays)); err != nil {
				_ = ch.Close()
				ch = nil
			} else {
				for _, sql := range []string{AddWorkrefColumnsSQL(), IngestionSchemaSQL(config.RetentionDays)} {
					if x := ch.Exec(ctx, sql); x != nil {
						slog.Warn("usage: additive schema init failed (non-fatal)", "error", x)
					}
				}
				if x := ensureTTL(ctx, ch, config.RetentionDays); x != nil {
					slog.Warn("usage: modify ttl failed (non-fatal)", "error", x)
				}
				ensurePartitioned(ctx, ch, config.RetentionDays)
				if x := ch.Exec(ctx, PartsLifetimeSQL); x != nil {
					slog.Warn("usage: old_parts_lifetime setting failed (non-fatal)", "error", x)
				}
			}
		}
	}
	if ctx.Err() != nil && ch != nil {
		_ = ch.Close()
		ch = nil
		err = ctx.Err()
	}
	e.mu.Lock()
	e.config = config
	e.bin = bin
	e.ch = ch
	if ch != nil {
		w := newLegacyWriter(ch, &e.counters, e.raiseHeal, e.options.Writer, e.now)
		e.writer = w
		ch.SetWakeHook(func() { w.poke(false); e.notifyWake() })
	}
	e.lastError = err
	e.mu.Unlock()
	if err != nil {
		return err
	}
	if ch == nil {
		return offline()
	}
	e.startMaintenance(ch, config.RetentionDays)
	return nil
}
func (e *Engine) Exec(ctx context.Context, sql string) error {
	ch := e.ClickHouse()
	if ch == nil {
		return offline()
	}
	return ch.Exec(ctx, sql)
}
func (e *Engine) InsertNDJSON(ctx context.Context, table, data string) error {
	ch := e.ClickHouse()
	if ch == nil {
		return offline()
	}
	err := ch.InsertNDJSON(ctx, table, data)
	if err != nil && !ch.ServerAlive() {
		e.raiseHeal()
	}
	return err
}
func (e *Engine) QueryRows(ctx context.Context, sql string) ([]any, error) {
	ch := e.ClickHouse()
	if ch == nil {
		return nil, offline()
	}
	return ch.QueryRows(ctx, sql)
}
func (e *Engine) TelemetryClickHouse() (*ClickHouse, error) {
	ch := e.ClickHouse()
	if ch == nil {
		return nil, offline()
	}
	if !ch.ServerAlive() {
		e.raiseHeal()
		return nil, core.Error{Kind: core.Upstream, Detail: "usage engine recovering"}
	}
	return ch, nil
}
func (e *Engine) raiseHeal() {
	select {
	case e.heal <- struct{}{}:
	default:
	}
}
func (e *Engine) SetRetention(ctx context.Context, days uint32) error {
	e.mu.Lock()
	e.config.RetentionDays = retentionFloor(days)
	e.mu.Unlock()
	if ch := e.ClickHouse(); ch != nil {
		return ensureTTL(ctx, ch, days)
	}
	return nil
}
func (e *Engine) SetMetricsInterval(secs uint64) {
	e.mu.Lock()
	e.config.MetricsIntervalSecs = secs
	e.mu.Unlock()
}
func (e *Engine) SetIdleStop(after time.Duration) {
	if after < 0 {
		after = 0
	}
	e.mu.Lock()
	e.idleAfter = after
	e.mu.Unlock()
	select {
	case e.idleChanged <- struct{}{}:
	default:
	}
}
func (e *Engine) idleLoop() {
	defer e.wg.Done()
	for {
		e.mu.RLock()
		after := e.idleAfter
		e.mu.RUnlock()
		every := e.options.IdleCheck
		if after > 0 && after < every {
			every = after
		}
		timer := time.NewTimer(every)
		select {
		case <-e.ctx.Done():
			timer.Stop()
			return
		case <-e.idleChanged:
			timer.Stop()
			continue
		case <-timer.C:
		}
		if after > 0 {
			if ch := e.ClickHouse(); ch != nil {
				_, _ = ch.MaybePark(e.ctx, after)
			}
		}
	}
}
func (e *Engine) Close() error {
	e.closeOnce.Do(func() {
		e.actions.closeAdmission()
		e.mu.Lock()
		e.closing = true
		e.mu.Unlock()
		e.closeRuntime()
		e.closeTailer()
		e.cancel()
		e.actions.wait()
		e.wg.Wait()
		e.reinit.Lock()
		defer e.reinit.Unlock()
		e.stopMaintenance()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := e.FlushIngestion(ctx); err != nil {
			slog.Warn("usage: shutdown journal retained", "error", err)
		}
		cancel()
		if _, err := e.flushMetrics(context.Background(), true); err != nil {
			slog.Debug("usage: final metrics flush failed", "error", err)
		}
		defer e.closeIngestion()
		e.mu.Lock()
		e.closed = true
		ch := e.ch
		w := e.writer
		e.writer = nil
		e.ch = nil
		e.mu.Unlock()
		if w != nil {
			w.stop(context.Background())
		}
		if ch != nil {
			_ = ch.Close()
		}
	})
	return nil
}
func ensureTTL(ctx context.Context, ch *ClickHouse, days uint32) error {
	rows, _ := ch.QueryRows(ctx, TableTTLsSQL)
	all := len(rows) == 3
	want := retentionFloor(days)
	for _, row := range rows {
		m, _ := row.(map[string]any)
		engine, _ := m["engine_full"].(string)
		n := ParseTTLDays(engine)
		all = all && n != nil
		if n != nil {
			all = all && *n == want
		}
	}
	if all {
		return nil
	}
	return ch.Exec(ctx, AlterTTLSQL(days))
}
func ensurePartitioned(ctx context.Context, ch *ClickHouse, days uint32) {
	for _, t := range PartitionedTables {
		rows, err := ch.QueryRows(ctx, PartitionKeySQL(t.Table))
		if err != nil {
			slog.Warn("usage: partition check failed (non-fatal)", "table", t.Table, "error", err)
			continue
		}
		if len(rows) == 0 {
			continue
		}
		m, _ := rows[0].(map[string]any)
		key, ok := m["partition_key"].(string)
		if !ok || key != "" {
			continue
		}
		cleanup := func() { _ = ch.Exec(ctx, "DROP TABLE IF EXISTS "+t.Table+"_repart SYNC") }
		if err = ch.Exec(ctx, RepartitionSQL(t, days)); err != nil {
			cleanup()
			continue
		}
		count := func(table string) *string {
			r, e := ch.QueryRows(ctx, "SELECT count() AS n FROM "+table)
			if e != nil || len(r) == 0 {
				return nil
			}
			m, ok := r[0].(map[string]any)
			if !ok {
				return nil
			}
			n, ok := m["n"]
			if !ok {
				return nil
			}
			b, e := json.Marshal(n)
			if e != nil {
				return nil
			}
			s := string(b)
			return &s
		}
		oldN, newN := count(t.Table), count(t.Table+"_repart")
		if oldN == nil || newN == nil || *oldN != *newN {
			slog.Warn("usage: repartition aborted — row counts differ", "table", t.Table)
			cleanup()
			continue
		}
		if err = ch.Exec(ctx, SwapSQL(t.Table)); err != nil {
			slog.Warn("usage: repartition swap failed (non-fatal)", "error", err)
		}
	}
}
