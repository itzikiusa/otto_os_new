// Source: otto-usage/schema.rs. DDL remains append-only for existing usage stores.
package usage

import (
	"fmt"
	"strconv"
	"strings"
)

func retentionFloor(n uint32) uint32 {
	if n < 1 {
		return 1
	}
	return n
}
func SchemaSQL(days uint32) string {
	return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS usage_events (
    ts                 DateTime64(3) DEFAULT now64(3),
    event_date         Date DEFAULT toDate(ts),
    workspace_id       String,
    session_id         String,
    provider           LowCardinality(String),
    model              LowCardinality(String),
    kind               LowCardinality(String),
    input_tokens       UInt64,
    output_tokens      UInt64,
    cache_read_tokens  UInt64,
    cache_write_tokens UInt64,
    cost_usd           Float64,
    duration_ms        UInt64,
    -- work-graph attribution (B1); nullable, empty on old rows
    repo_id            LowCardinality(String) DEFAULT '',
    branch             LowCardinality(String) DEFAULT '',
    pr_number          LowCardinality(String) DEFAULT '',
    story_id           LowCardinality(String) DEFAULT '',
    swarm_task_id      LowCardinality(String) DEFAULT '',
    workflow_id        LowCardinality(String) DEFAULT '',
    channel            LowCardinality(String) DEFAULT '',
    review_id          LowCardinality(String) DEFAULT '',
    origin             LowCardinality(String) DEFAULT ''
) ENGINE = MergeTree
PARTITION BY toYYYYMM(event_date)
ORDER BY (event_date, provider, session_id, ts)
TTL event_date + INTERVAL %d DAY
SETTINGS ttl_only_drop_parts = 1, old_parts_lifetime = 60;

CREATE TABLE IF NOT EXISTS system_metrics (
    ts              DateTime64(3) DEFAULT now64(3),
    metric_date     Date DEFAULT toDate(ts),
    host            LowCardinality(String),
    cpu_pct         Float64,
    mem_used_mb     Float64,
    mem_total_mb    Float64,
    mem_pct         Float64,
    load_avg_1      Float64,
    process_rss_mb  Float64,
    process_cpu_pct Float64,
    active_sessions UInt32
) ENGINE = MergeTree
PARTITION BY toYYYYMM(metric_date)
ORDER BY (metric_date, ts)
TTL metric_date + INTERVAL %d DAY
SETTINGS ttl_only_drop_parts = 1, old_parts_lifetime = 60;`, retentionFloor(days), retentionFloor(days))
}
func AddWorkrefColumnsSQL() string {
	return `ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS repo_id       LowCardinality(String) DEFAULT '';
ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS branch        LowCardinality(String) DEFAULT '';
ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS pr_number     LowCardinality(String) DEFAULT '';
ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS story_id      LowCardinality(String) DEFAULT '';
ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS swarm_task_id LowCardinality(String) DEFAULT '';
ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS workflow_id   LowCardinality(String) DEFAULT '';
ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS channel       LowCardinality(String) DEFAULT '';
ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS review_id     LowCardinality(String) DEFAULT '';
ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS origin        LowCardinality(String) DEFAULT '';`
}
func IngestionSchemaSQL(days uint32) string {
	table := strings.SplitN(SchemaSQL(days), ";\n", 2)[0]
	table = strings.ReplaceAll(table, "CREATE TABLE IF NOT EXISTS usage_events (", "CREATE TABLE IF NOT EXISTS usage_events_durable (\n    event_id String,")
	table = strings.ReplaceAll(table, "ENGINE = MergeTree", "ENGINE = ReplacingMergeTree")
	table = strings.ReplaceAll(table, "ORDER BY (event_date, provider, session_id, ts)", "ORDER BY (event_date, session_id, event_id)")
	return table + ";\nCREATE VIEW IF NOT EXISTS usage_accounted AS SELECT * FROM usage_events UNION ALL SELECT * EXCEPT(event_id) FROM usage_events_durable FINAL"
}
func AlterTTLSQL(days uint32) string {
	n := retentionFloor(days)
	return fmt.Sprintf("ALTER TABLE usage_events MODIFY TTL event_date + INTERVAL %d DAY SETTINGS materialize_ttl_after_modify = 0;\nALTER TABLE system_metrics MODIFY TTL metric_date + INTERVAL %d DAY SETTINGS materialize_ttl_after_modify = 0;\nALTER TABLE usage_events_durable MODIFY TTL event_date + INTERVAL %d DAY SETTINGS materialize_ttl_after_modify = 0;", n, n, n)
}

const TableTTLsSQL = "SELECT name, engine_full FROM system.tables WHERE database = currentDatabase() AND name IN ('usage_events', 'system_metrics', 'usage_events_durable')"

func ParseTTLDays(engine string) *uint32 {
	i := strings.Index(engine, "TTL ")
	if i < 0 {
		return nil
	}
	rest := engine[i:]
	i = strings.Index(rest, "toIntervalDay(")
	if i < 0 {
		return nil
	}
	rest = rest[i+len("toIntervalDay("):]
	i = strings.IndexByte(rest, ')')
	if i < 0 {
		return nil
	}
	v, e := strconv.ParseUint(strings.TrimSpace(rest[:i]), 10, 32)
	if e != nil {
		return nil
	}
	n := uint32(v)
	return &n
}

const PartsLifetimeSQL = "ALTER TABLE usage_events MODIFY SETTING old_parts_lifetime = 60, ttl_only_drop_parts = 1;\nALTER TABLE system_metrics MODIFY SETTING old_parts_lifetime = 60, ttl_only_drop_parts = 1;"

type PartitionedTable struct{ Table, DateColumn, OrderBy string }

var PartitionedTables = [2]PartitionedTable{{"usage_events", "event_date", "(event_date, provider, session_id, ts)"}, {"system_metrics", "metric_date", "(metric_date, ts)"}}

func PartitionKeySQL(table string) string {
	return fmt.Sprintf("SELECT partition_key FROM system.tables WHERE database = currentDatabase() AND name = '%s'", table)
}
func RepartitionSQL(t PartitionedTable, days uint32) string {
	return fmt.Sprintf("DROP TABLE IF EXISTS %s_repart SYNC;\nCREATE TABLE %s_repart AS %s ENGINE = MergeTree\nPARTITION BY toYYYYMM(%s)\nORDER BY %s\nTTL %s + INTERVAL %d DAY\nSETTINGS ttl_only_drop_parts = 1, old_parts_lifetime = 60;\nINSERT INTO %s_repart SELECT * FROM %s", t.Table, t.Table, t.Table, t.DateColumn, t.OrderBy, t.DateColumn, retentionFloor(days), t.Table, t.Table)
}
func SwapSQL(table string) string {
	return fmt.Sprintf("EXCHANGE TABLES %s AND %s_repart;\nDROP TABLE %s_repart SYNC", table, table, table)
}
