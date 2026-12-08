SELECT {ts_utc} AS ts, cluster_id, namespace, workload, pod, container, kind, class, reason, exit_code, detail, actor
         FROM k8s_events WHERE {where_}
         ORDER BY {col} {dir}, ts DESC LIMIT {limit} OFFSET {offset}