

CREATE TABLE IF NOT EXISTS {LATEST_TABLE} (
    cluster_id  LowCardinality(String),
    namespace   LowCardinality(String),
    workload    LowCardinality(String),
    metric      LowCardinality(String),
    pod         String,
    series      UInt64,
    labels      Map(LowCardinality(String), String),
    last_ts     DateTime64(3),
    last_value  Float64
) ENGINE = ReplacingMergeTree(last_ts)
PARTITION BY cluster_id
ORDER BY (cluster_id, metric, namespace, workload, pod, series)
TTL toDateTime(last_ts) + INTERVAL {latest} DAY;

CREATE TABLE IF NOT EXISTS {PODS_TABLE} (
    t           DateTime,
    cluster_id  LowCardinality(String),
    namespace   LowCardinality(String),
    workload    LowCardinality(String),
    pod         String,
    n           SimpleAggregateFunction(sum, UInt64),
    last        SimpleAggregateFunction(max, DateTime64(3))
) ENGINE = AggregatingMergeTree
PARTITION BY (cluster_id, toYYYYMM(t))
ORDER BY (cluster_id, t, namespace, workload, pod)
TTL t + INTERVAL {ttl} DAY;