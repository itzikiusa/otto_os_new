SELECT workload, {b_utc} AS t, sum(v) AS v FROM (
           SELECT workload, {b} AS b, pod, series, {agg} AS v
           FROM ({src})
           GROUP BY workload, b, pod, series
         ) GROUP BY workload, b ORDER BY workload, b