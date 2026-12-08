package monitor

// Source: monitor/schema.rs::ensure and monitor/schema/backfill.rs. Staging
// tables are disposable; completed materialized views are the checkpoints.
import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/k8s"
	"strconv"
	"strings"
	"time"
)

type SchemaOptions struct {
	Now   func() time.Time
	Pause func(context.Context, time.Duration) error
	// Warn reports source best-effort index/raw-partition cleanup failures.
	Warn func(error)
}
type SchemaService struct {
	sink    k8s.MonitorSink
	options SchemaOptions
	gate    chan struct{}
}

func NewSchemaService(sink k8s.MonitorSink, o SchemaOptions) *SchemaService {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Pause == nil {
		o.Pause = func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		}
	}
	s := &SchemaService{sink: sink, options: o, gate: make(chan struct{}, 1)}
	s.gate <- struct{}{}
	return s
}
func (s *SchemaService) acquire(ctx context.Context) (func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.gate:
		return func() { s.gate <- struct{}{} }, nil
	}
}
func (s *SchemaService) warn(e error) {
	if e != nil && s.options.Warn != nil {
		s.options.Warn(e)
	}
}
func (s *SchemaService) Ensure(ctx context.Context, retention uint32) error {
	release, e := s.acquire(ctx)
	if e != nil {
		return e
	}
	defer release()
	if s.sink == nil {
		return core.Error{Kind: core.Internal, Detail: "Kubernetes monitoring sink is not configured"}
	}
	for _, q := range []string{SchemaSQL(retention), WideSchemaSQL(retention), WideViewsSQL()} {
		if e = s.sink.Exec(ctx, q); e != nil {
			return e
		}
	}
	if rows, e := s.sink.QueryRows(ctx, WideTIndexPresentSQL()); e == nil {
		have := map[string]bool{}
		for _, r := range rows {
			if name, ok := rowString(r, "name"); ok {
				have[name] = true
			}
		}
		for _, table := range WideTables() {
			if !have[table] {
				s.warn(s.sink.Exec(ctx, WideTIndexAddSQL(table)))
			}
		}
	}
	migrated, e := s.migrate(ctx, retention)
	if e != nil {
		return e
	}
	if !migrated {
		return nil
	}
	if rows, e := s.sink.QueryRows(ctx, ExpiredRawPartitionsSQL(retention)); e == nil {
		for _, r := range rows {
			if pid, ok := rowString(r, "pid"); ok {
				s.warn(s.sink.Exec(ctx, DropRawPartitionSQL(pid)))
			}
		}
	}
	return nil
}

// Migrate exposes the same recovery operation for host lifecycle tests; it
// shares Ensure's serialization so run-now cannot overlap a rebuild.
func (s *SchemaService) Migrate(ctx context.Context, retention uint32) (bool, error) {
	release, e := s.acquire(ctx)
	if e != nil {
		return false, e
	}
	defer release()
	if s.sink == nil {
		return false, core.Error{Kind: core.Internal, Detail: "Kubernetes monitoring sink is not configured"}
	}
	return s.migrate(ctx, retention)
}
func rowString(row any, key string) (string, bool) {
	m, _ := row.(map[string]any)
	v, ok := m[key].(string)
	return v, ok
}
func rowCount(row any, key string) uint64 {
	m, _ := row.(map[string]any)
	v := m[key]
	switch n := v.(type) {
	case string:
		if strings.HasPrefix(n, "+") {
			n = n[1:]
		}
		if n == "" {
			return 0
		}
		for _, b := range []byte(n) {
			if b < '0' || b > '9' {
				return 0
			}
		}
		u, err := strconv.ParseUint(n, 10, 64)
		if err != nil {
			return 0
		}
		return u
	case json.Number:
		u, err := strconv.ParseUint(n.String(), 10, 64)
		if err != nil {
			return 0
		}
		return u
	case uint64:
		return n
	case int64:
		if n >= 0 {
			return uint64(n)
		}
	case int:
		if n >= 0 {
			return uint64(n)
		}
	}
	return 0
}

type historyPlan struct {
	topup  bool
	after  string
	afterT uint64
}

func hasHistory(table string) bool {
	if table == PodsTable {
		return true
	}
	for _, r := range Rollups {
		if table == r.Table {
			return true
		}
	}
	return false
}
func (s *SchemaService) planFor(ctx context.Context, table string) (historyPlan, error) {
	if !hasHistory(table) {
		return historyPlan{}, nil
	}
	target, e := s.sink.QueryRows(ctx, "SELECT count() AS n, toString(min(toDate(t))) AS lo, toString(max(toDate(t))) AS hi, toUInt32(max(t)) AS hi_t FROM "+table)
	if e != nil {
		return historyPlan{}, e
	}
	if len(target) == 0 || rowCount(target[0], "n") == 0 {
		return historyPlan{}, nil
	}
	raw, e := s.sink.QueryRows(ctx, "SELECT count() AS n, toString(min(sample_date)) AS lo FROM k8s_samples")
	if e != nil {
		return historyPlan{}, e
	}
	lo, _ := rowString(target[0], "lo")
	hi, _ := rowString(target[0], "hi")
	predates := true
	if len(raw) > 0 && rowCount(raw[0], "n") > 0 {
		rawLo, _ := rowString(raw[0], "lo")
		predates = lo < rawLo
	}
	return historyPlan{predates, hi, rowCount(target[0], "hi_t")}, nil
}
func backfillTargets() [][2]string {
	targets := [][2]string{}
	for _, r := range Rollups {
		targets = append(targets, [2]string{r.Table, r.View})
	}
	return append(targets, [2]string{LatestTable, latestView}, [2]string{PodsTable, podsView})
}
func monitorDay(s string) (time.Time, error) {
	// Chrono's %Y-%m-%d parser permits unpadded month/day. ClickHouse supplies
	// ISO calendar dates; compare original strings where source compares them.
	return time.Parse("2006-1-2", s)
}
func (s *SchemaService) migrate(ctx context.Context, retention uint32) (bool, error) {
	rows, e := s.sink.QueryRows(ctx, "SELECT name FROM system.tables WHERE database = currentDatabase() AND startsWith(name, 'k8s_')")
	if e != nil {
		return false, e
	}
	present := map[string]bool{}
	for _, r := range rows {
		if name, ok := rowString(r, "name"); ok {
			present[name] = true
		}
	}
	targets := backfillTargets()
	all := true
	for _, t := range targets {
		stage := t[0] + "_backfill"
		if present[t[1]] && present[stage] {
			if e = s.sink.Exec(ctx, "DROP TABLE IF EXISTS "+stage+" SYNC"); e != nil {
				return false, e
			}
		}
		all = all && present[t[1]]
	}
	if all {
		if present[backfillJournal] {
			if e = s.sink.Exec(ctx, "DROP TABLE IF EXISTS "+backfillJournal+" SYNC"); e != nil {
				return false, e
			}
		}
		return false, nil
	}
	if !present[backfillJournal] {
		for _, t := range targets {
			if present[t[1]] {
				delete(present, t[1])
				if e = s.sink.Exec(ctx, "DROP VIEW IF EXISTS "+t[1]+" SYNC"); e != nil {
					return false, e
				}
			}
		}
		if e = s.sink.Exec(ctx, "CREATE TABLE IF NOT EXISTS "+backfillJournal+" (version UInt8) ENGINE = TinyLog"); e != nil {
			return false, e
		}
	}
	parts, e := s.sink.QueryRows(ctx, BackfillPartitionsSQL())
	if e != nil {
		return false, e
	}
	now := s.options.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	viewSQL := ViewsSQL()
	for _, t := range targets {
		table, view := t[0], t[1]
		if present[view] {
			continue
		}
		prefix := "INSERT INTO " + table + "\n"
		viewPrefix := "CREATE MATERIALIZED VIEW IF NOT EXISTS " + view + " TO "
		createView := ""
		for _, q := range strings.Split(viewSQL, ";") {
			q = strings.TrimSpace(q)
			if strings.HasPrefix(q, viewPrefix) {
				createView = q
				break
			}
		}
		if createView == "" {
			panic("every backfill target has a view")
		}
		plan, e := s.planFor(ctx, table)
		if e != nil {
			return false, e
		}
		if plan.topup {
			nowRows, e := s.sink.QueryRows(ctx, "SELECT toUnixTimestamp64Milli(now64(3)) AS now_ms")
			if e != nil {
				return false, e
			}
			var upto uint64
			if len(nowRows) > 0 {
				upto = rowCount(nowRows[0], "now_ms")
			}
			if upto == 0 {
				return false, core.Error{Kind: core.Internal, Detail: "k8s monitor: ClickHouse returned no now64()"}
			}
			if e = s.sink.Exec(ctx, createView); e != nil {
				return false, e
			}
			for _, part := range parts {
				cluster, _ := rowString(part, "cluster_id")
				date, _ := rowString(part, "d")
				day, e := monitorDay(date)
				if e != nil {
					continue
				}
				if date < plan.after {
					continue
				}
				var afterT *uint64
				if date == plan.after {
					afterT = &plan.afterT
				}
				for _, q := range topupStatements(cluster, date, int64(today.Sub(day)/(24*time.Hour)), retention, upto, afterT) {
					if strings.HasPrefix(q, prefix) {
						if e = s.sink.Exec(ctx, q); e != nil {
							return false, e
						}
						if e = s.options.Pause(ctx, 50*time.Millisecond); e != nil {
							return false, e
						}
					}
				}
			}
			continue
		}
		stage := table + "_backfill"
		for _, q := range []string{"DROP TABLE IF EXISTS " + stage + " SYNC", "CREATE TABLE " + stage + " AS " + table} {
			if e = s.sink.Exec(ctx, q); e != nil {
				return false, e
			}
		}
		for _, part := range parts {
			cluster, _ := rowString(part, "cluster_id")
			date, _ := rowString(part, "d")
			day, e := monitorDay(date)
			if e != nil {
				continue
			}
			for _, q := range BackfillSQL(cluster, date, int64(today.Sub(day)/(24*time.Hour)), retention) {
				if selectSQL, ok := strings.CutPrefix(q, prefix); ok {
					if e = s.sink.Exec(ctx, "INSERT INTO "+stage+"\n"+selectSQL); e != nil {
						return false, e
					}
					if e = s.options.Pause(ctx, 50*time.Millisecond); e != nil {
						return false, e
					}
				}
			}
		}
		for _, q := range []string{fmt.Sprintf("EXCHANGE TABLES %s AND %s", stage, table), createView, "DROP TABLE IF EXISTS " + stage + " SYNC"} {
			if e = s.sink.Exec(ctx, q); e != nil {
				return false, e
			}
		}
	}
	if e = s.sink.Exec(ctx, "DROP TABLE IF EXISTS "+backfillJournal+" SYNC"); e != nil {
		return false, e
	}
	return true, nil
}
