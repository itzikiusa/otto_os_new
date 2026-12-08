SELECT {t} AS t, cluster_id, namespace, workload, metric, pod, cityHash64(labels) AS series, labels,
       min(value) AS v_min, max(value) AS v_max, sum(value) AS v_sum, count() AS n, max((ts, value)) AS v_last
FROM k8s_samples{filter}
GROUP BY t, cluster_id, namespace, workload, metric, pod, labels