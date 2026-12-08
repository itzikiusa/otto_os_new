SELECT cluster_id, namespace, workload, sum(c) AS n FROM (
           SELECT cluster_id, namespace, workload, toUInt64(n) AS c FROM {pods} WHERE t >= toDateTime({from})
           UNION ALL
           SELECT cluster_id, namespace, workload, toUInt64(1) AS c FROM k8s_events WHERE {r}
         ) GROUP BY cluster_id, namespace, workload ORDER BY cluster_id, namespace, workload