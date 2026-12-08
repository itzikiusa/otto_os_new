SELECT {t} AS t, cluster_id, namespace, workload, pod, count() AS n, max(ts) AS last
FROM k8s_samples{filter}
GROUP BY t, cluster_id, namespace, workload, pod