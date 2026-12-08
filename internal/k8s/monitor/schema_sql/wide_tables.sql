;

CREATE TABLE IF NOT EXISTS {wl} (
    t           DateTime,
    cluster_id  LowCardinality(String),
    namespace   LowCardinality(String),
    workload    LowCardinality(String),
    n           SimpleAggregateFunction(sum, UInt64),
    pods_max    SimpleAggregateFunction(max, UInt64),{AGG},
    {T_INDEX}
) ENGINE = AggregatingMergeTree
PARTITION BY (cluster_id, {part})
ORDER BY (cluster_id, {prefix}, namespace, workload, t)
TTL t + INTERVAL {keep} DAY
{settings};

CREATE TABLE IF NOT EXISTS {pod} (
    t           DateTime,
    cluster_id  LowCardinality(String),
    namespace   LowCardinality(String),
    workload    LowCardinality(String),
    pod         String,
    n           SimpleAggregateFunction(sum, UInt64),{AGG},
    {T_INDEX}
) ENGINE = AggregatingMergeTree
PARTITION BY (cluster_id, {part})
ORDER BY (cluster_id, {prefix}, namespace, workload, pod, t)
TTL t + INTERVAL {keep} DAY
{settings}