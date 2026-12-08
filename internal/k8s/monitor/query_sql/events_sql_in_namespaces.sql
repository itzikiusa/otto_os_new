SELECT {ts_utc} AS ts, namespace, workload, pod, container, kind, class, reason, exit_code, detail, actor
         FROM k8s_events
         WHERE cluster_id = {cid} AND {range}{kind}{wl}{ns}
         ORDER BY ts DESC LIMIT {limit}