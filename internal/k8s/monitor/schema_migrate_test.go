package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type schemaPeer struct {
	mu             sync.Mutex
	tables         map[string]bool
	stats          map[string]map[string]any
	parts          []any
	execs, queries []string
	failExec       func(string) error
	failQuery      func(string) error
}

func (s *schemaPeer) Available() bool { return true }
func (s *schemaPeer) InsertNDJSON(context.Context, string, string) error {
	return errors.New("unexpected insert")
}
func (s *schemaPeer) Exec(ctx context.Context, q string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.execs = append(s.execs, q)
	if s.failExec != nil {
		if e := s.failExec(q); e != nil {
			return e
		}
	}
	for _, v := range Views() {
		if strings.HasPrefix(q, "CREATE MATERIALIZED VIEW IF NOT EXISTS "+v+" TO ") {
			s.tables[v] = true
		}
		if q == "DROP VIEW IF EXISTS "+v+" SYNC" {
			delete(s.tables, v)
		}
	}
	if strings.HasPrefix(q, "CREATE TABLE IF NOT EXISTS "+backfillJournal+" ") {
		s.tables[backfillJournal] = true
	}
	if q == "DROP TABLE IF EXISTS "+backfillJournal+" SYNC" {
		delete(s.tables, backfillJournal)
	}
	return nil
}
func (s *schemaPeer) QueryRows(ctx context.Context, q string) ([]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries = append(s.queries, q)
	if s.failQuery != nil {
		if e := s.failQuery(q); e != nil {
			return nil, e
		}
	}
	if strings.Contains(q, "system.tables") {
		out := []any{}
		for n := range s.tables {
			out = append(out, map[string]any{"name": n})
		}
		return out, nil
	}
	if q == BackfillPartitionsSQL() {
		return s.parts, nil
	}
	for k, v := range s.stats {
		if strings.Contains(q, k) {
			return []any{v}, nil
		}
	}
	return nil, nil
}
func schemaFixture() (*schemaPeer, SchemaOptions) {
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	p := &schemaPeer{tables: map[string]bool{}, stats: map[string]map[string]any{}, parts: []any{map[string]any{"cluster_id": "c1", "d": "2026-10-19"}, map[string]any{"cluster_id": "c1", "d": "2026-10-20"}, map[string]any{"cluster_id": "c1", "d": "invalid"}}}
	return p, SchemaOptions{Now: func() time.Time { return now }, Pause: func(context.Context, time.Duration) error { return nil }}
}
func indexSQL(qs []string, prefix string) int {
	for i, q := range qs {
		if strings.HasPrefix(q, prefix) {
			return i
		}
	}
	return -1
}
func TestSourceMonitorMigrationMissingHourViewPreservesOldHistory(t *testing.T) {
	p, o := schemaFixture()
	for _, v := range Views() {
		p.tables[v] = true
	}
	delete(p.tables, Rollup1H.View)
	p.stats["FROM k8s_samples_1h"] = map[string]any{"n": "2000", "lo": "2026-07-27", "hi": "2026-10-19", "hi_t": "1790000000"}
	p.stats["min(sample_date)"] = map[string]any{"n": "500", "lo": "2026-10-19"}
	p.stats["now64(3)"] = map[string]any{"now_ms": "1790000999000"}
	service := NewSchemaService(p, o)
	migrated, e := service.Migrate(context.Background(), 90)
	if e != nil || !migrated {
		t.Fatal(migrated, e)
	}
	for _, q := range p.execs {
		if strings.Contains(q, "EXCHANGE TABLES k8s_samples_1h_backfill") || strings.Contains(q, "CREATE TABLE k8s_samples_1h_backfill") {
			t.Fatal("old hour history replaced", q)
		}
	}
	view := indexSQL(p.execs, "CREATE MATERIALIZED VIEW IF NOT EXISTS k8s_samples_1h_mv TO ")
	if view < 0 {
		t.Fatal("view not restored")
	}
	tops := []string{}
	for i, q := range p.execs {
		if strings.HasPrefix(q, "INSERT INTO k8s_samples_1h\n") {
			if i <= view || !strings.Contains(q, "toUnixTimestamp64Milli(ts) < 1790000999000") {
				t.Fatal(q)
			}
			tops = append(tops, q)
		}
	}
	if len(tops) != 2 || !strings.Contains(tops[0], "2026-10-19") || !strings.Contains(tops[0], "intDiv(toUInt32(toUnixTimestamp(ts)), 3600) * 3600) > toDateTime(1790000000)") || !strings.Contains(tops[1], "2026-10-20") || strings.Contains(tops[1], "> toDateTime(") {
		t.Fatal(tops)
	}
	if indexSQL(p.execs, "EXCHANGE TABLES k8s_samples_1m_backfill AND k8s_samples_1m") < 0 {
		t.Fatal("raw-covered tier not rebuilt")
	}
	if p.tables[backfillJournal] {
		t.Fatal("journal not removed")
	}
}
func TestSourceMonitorMigrationCheckpointAfterViewAndAllPresentCleanup(t *testing.T) {
	p, o := schemaFixture()
	p.tables[backfillJournal] = true
	fail := errors.New("lost final ack")
	once := false
	p.failExec = func(q string) error {
		if q == "DROP TABLE IF EXISTS k8s_samples_1m_backfill SYNC" && p.tables[Rollup1M.View] && !once {
			once = true
			return fail
		}
		return nil
	}
	service := NewSchemaService(p, o)
	if _, e := service.Migrate(context.Background(), 14); !errors.Is(e, fail) {
		t.Fatal(e)
	}
	first := len(p.execs)
	p.tables[Rollup1M.Table+"_backfill"] = true
	if migrated, e := service.Migrate(context.Background(), 14); e != nil || !migrated {
		t.Fatal(migrated, e)
	}
	for _, q := range p.execs[first:] {
		if strings.HasPrefix(q, "EXCHANGE TABLES k8s_samples_1m_backfill") || strings.HasPrefix(q, "INSERT INTO k8s_samples_1m_backfill") {
			t.Fatal("completed tier rebuilt", q)
		}
	}
	p.tables[backfillJournal] = true
	p.tables[LatestTable+"_backfill"] = true
	start := len(p.execs)
	if migrated, e := service.Migrate(context.Background(), 14); e != nil || migrated {
		t.Fatal(migrated, e)
	}
	if indexSQL(p.execs[start:], "DROP TABLE IF EXISTS k8s_latest_backfill SYNC") < 0 || p.tables[backfillJournal] {
		t.Fatal(p.execs[start:])
	}
}
func TestSourceMonitorEnsureOrderingBestEffortIndexAndRawDrop(t *testing.T) {
	p, o := schemaFixture()
	for _, v := range Views() {
		p.tables[v] = true
	}
	service := NewSchemaService(p, o)
	p.failQuery = func(q string) error {
		if strings.Contains(q, "data_skipping_indices") {
			return errors.New("optional index lookup")
		}
		return nil
	}
	if e := service.Ensure(context.Background(), 14); e != nil {
		t.Fatal(e)
	}
	if len(p.execs) != 3 || p.execs[0] != SchemaSQL(14) || p.execs[1] != WideSchemaSQL(14) || p.execs[2] != WideViewsSQL() {
		t.Fatal("DDL ordering", len(p.execs))
	}
	p, o = schemaFixture()
	p.stats["data_skipping_indices"] = map[string]any{"name": "k8s_wl_1m"}
	p.stats["SELECT DISTINCT _partition_id"] = map[string]any{"pid": "a'b"}
	optional := errors.New("optional ddl")
	p.failExec = func(q string) error {
		if strings.HasPrefix(q, "ALTER TABLE k8s_") || strings.Contains(q, "DROP PARTITION ID") {
			return optional
		}
		return nil
	}
	warnings := 0
	o.Warn = func(error) { warnings++ }
	service = NewSchemaService(p, o)
	if e := service.Ensure(context.Background(), 14); e != nil {
		t.Fatal(e)
	}
	if warnings != 6 {
		t.Fatal("five absent indexes and one raw drop", warnings)
	}
	if indexSQL(p.execs, "ALTER TABLE k8s_samples DROP PARTITION ID 'a\\'b'") < 0 {
		t.Fatal("raw drop absent")
	}
	required := errors.New("required ddl")
	p.failExec = func(q string) error {
		if q == SchemaSQL(14) {
			return required
		}
		return nil
	}
	if e := service.Ensure(context.Background(), 14); !errors.Is(e, required) {
		t.Fatal(e)
	}
}
func TestSourceMonitorTopUpRequiresNowAndHonorsCancellation(t *testing.T) {
	p, o := schemaFixture()
	p.tables[backfillJournal] = true
	p.stats["FROM k8s_samples_1m"] = map[string]any{"n": "1", "lo": "2026-01-01", "hi": "2026-10-19"}
	s := NewSchemaService(p, o)
	if _, e := s.Migrate(context.Background(), 14); e == nil || !strings.Contains(e.Error(), "ClickHouse returned no now64()") {
		t.Fatal(e)
	}
	p, o = schemaFixture()
	o.Pause = func(ctx context.Context, d time.Duration) error {
		if d != 50*time.Millisecond {
			t.Error(d)
		}
		return context.Canceled
	}
	s = NewSchemaService(p, o)
	if _, e := s.Migrate(context.Background(), 14); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if indexSQL(p.execs, "EXCHANGE TABLES") >= 0 {
		t.Fatal("partial stage exchanged")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := s.Ensure(ctx, 14); !errors.Is(e, context.Canceled) {
		t.Fatal(fmt.Sprint(e))
	}
}

func TestSourceMonitorBackfillUnsignedCountParsing(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want uint64
	}{{"18446744073709551616", 0}, {"+1", 1}, {" 1", 0}, {"-1", 0}, {json.Number("1.0"), 0}, {json.Number("18446744073709551616"), 0}, {"18446744073709551615", ^uint64(0)}} {
		if got := rowCount(map[string]any{"n": tc.v}, "n"); got != tc.want {
			t.Errorf("%v =>%d want%d", tc.v, got, tc.want)
		}
	}
}
