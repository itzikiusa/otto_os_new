SELECT cluster_id, namespace, workload, pod, tupleElement(max(v_last), 2) AS mem, argMax(metric, v_last) AS gauge
         FROM ({src})
         GROUP BY cluster_id, namespace, workload, pod