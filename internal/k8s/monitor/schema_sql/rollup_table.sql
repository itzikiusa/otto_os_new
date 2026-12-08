

CREATE TABLE IF NOT EXISTS {table} (
    t           DateTime,
    cluster_id  LowCardinality(String),
    namespace   LowCardinality(String),
    workload    LowCardinality(String),
    metric      LowCardinality(String),
    pod         String,
    series      UInt64,
    labels      SimpleAggregateFunction(any, Map(String, String)),
    v_min       SimpleAggregateFunction(min, Float64),
    v_max       SimpleAggregateFunction(max, Float64),
    v_sum       SimpleAggregateFunction(sum, Float64),
    n           SimpleAggregateFunction(sum, UInt64),
    v_last      SimpleAggregateFunction(max, Tuple(DateTime64(3), Float64))
) ENGINE = AggregatingMergeTree
PARTITION BY (cluster_id, {part})
ORDER BY (cluster_id, metric, toStartOfHour(t), namespace, workload, pod, series, t)
TTL t + INTERVAL {keep} DAY{drop_parts};