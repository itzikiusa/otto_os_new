CREATE TABLE IF NOT EXISTS k8s_samples (
    ts            DateTime64(3),
    sample_date   Date DEFAULT toDate(ts),
    cluster_id    LowCardinality(String),
    namespace     LowCardinality(String),
    workload_kind LowCardinality(String),
    workload      LowCardinality(String),
    pod           String,
    container     LowCardinality(String),
    metric        LowCardinality(String),
    labels        Map(LowCardinality(String), String),
    value         Float64
) ENGINE = MergeTree
PARTITION BY (cluster_id, sample_date)
ORDER BY (cluster_id, namespace, workload, metric, pod, ts)
TTL sample_date + INTERVAL {raw} DAY
SETTINGS ttl_only_drop_parts = 1;

ALTER TABLE k8s_samples ADD INDEX IF NOT EXISTS ts_minmax ts TYPE minmax GRANULARITY 1;

ALTER TABLE k8s_samples MODIFY SETTING ttl_only_drop_parts = 1;

CREATE TABLE IF NOT EXISTS k8s_events (
    ts          DateTime64(3),
    event_date  Date DEFAULT toDate(ts),
    cluster_id  LowCardinality(String),
    namespace   LowCardinality(String),
    workload    LowCardinality(String),
    pod         String,
    container   LowCardinality(String),
    kind        LowCardinality(String),
    class       LowCardinality(String),
    reason      String,
    exit_code   Int32,
    detail      String,
    actor       String
) ENGINE = MergeTree
PARTITION BY (cluster_id, event_date)
ORDER BY (cluster_id, ts)
TTL event_date + INTERVAL {ttl} DAY;