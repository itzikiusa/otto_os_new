SELECT cluster_id, namespace, workload, pod, kind, class, count() AS n
         FROM k8s_events
         WHERE cluster_id IN ({cids}) AND kind IN ('restart', 'churn') AND {range}{ns}
         GROUP BY cluster_id, namespace, workload, pod, kind, class