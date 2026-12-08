SELECT cluster_id, namespace, workload, pod, max(last) AS last_seen FROM {pods}
         WHERE t >= toDateTime({from}){f}
         GROUP BY cluster_id, namespace, workload, pod ORDER BY last_seen DESC LIMIT {limit}