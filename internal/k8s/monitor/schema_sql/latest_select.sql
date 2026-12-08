SELECT cluster_id, namespace, workload, metric, pod, cityHash64(labels) AS series, labels,
       max(ts) AS last_ts, argMax(value, ts) AS last_value
FROM k8s_samples{filter}
GROUP BY cluster_id, namespace, workload, metric, pod, labels