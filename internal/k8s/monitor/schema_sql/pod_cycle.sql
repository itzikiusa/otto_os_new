CREATE TABLE IF NOT EXISTS {POD_CYCLE_TABLE} (
    ts          DateTime,
    cluster_id  LowCardinality(String),
    namespace   LowCardinality(String),
    workload    LowCardinality(String),
    pod         String,
    mem         Float64,
    has_mem     UInt8,
    req         Float64,
    err         Float64,
    lat_sum     Float64,
    lat_cnt     Float64,
    hist        Map(String, Float64)
) ENGINE = Null