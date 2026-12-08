SELECT {t} AS t, cluster_id, namespace, workload, pod,
       count() AS n, countIf(has_mem = 1) AS mem_n, sumIf(mem, has_mem = 1) AS mem_sum, maxIf(mem, has_mem = 1) AS mem_max,
       max(if(has_mem = 1, (ts, mem), (toDateTime(0), toFloat64(0)))) AS mem_last,
       sum(req) AS req, sum(err) AS err, sum(lat_sum) AS lat_sum, sum(lat_cnt) AS lat_cnt, sumMap(hist) AS hist
FROM {POD_CYCLE_TABLE}
GROUP BY t, cluster_id, namespace, workload, pod