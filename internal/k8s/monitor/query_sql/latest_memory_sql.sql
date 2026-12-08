SELECT cluster_id, namespace, workload, pod, argMax(last_value, last_ts) AS mem, argMax(metric, last_ts) AS gauge
         FROM {latest}
         WHERE cluster_id IN ({cids}) AND metric IN ({gauges}) AND last_ts >= now() - INTERVAL {lookback_secs} SECOND{ns}
         GROUP BY cluster_id, namespace, workload, pod