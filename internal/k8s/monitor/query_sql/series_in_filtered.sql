SELECT {b_utc} AS t, sum(v) AS v FROM (
           SELECT {b} AS b, pod, series, {agg} AS v
           FROM ({src})
           GROUP BY b, pod, series
         ) GROUP BY b ORDER BY b