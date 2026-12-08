SELECT {t} AS t, cluster_id, namespace, workload,
       count() AS n, max(pods) AS pods_max, sum(mn) AS mem_n, sum(ms) AS mem_sum, max(mx) AS mem_max,
       max(if(mn > 0, (ts, ms), (toDateTime(0), toFloat64(0)))) AS mem_last,
       sum(rq) AS req, sum(er) AS err, sum(ls) AS lat_sum, sum(lc) AS lat_cnt, sumMap(h) AS hist
FROM (
  SELECT ts, cluster_id, namespace, workload, count() AS pods, countIf(has_mem = 1) AS mn,
         sumIf(mem, has_mem = 1) AS ms, maxIf(mem, has_mem = 1) AS mx,
         sum(req) AS rq, sum(err) AS er, sum(lat_sum) AS ls, sum(lat_cnt) AS lc, sumMap(hist) AS h
  FROM {POD_CYCLE_TABLE}
  GROUP BY ts, cluster_id, namespace, workload
)
GROUP BY t, cluster_id, namespace, workload