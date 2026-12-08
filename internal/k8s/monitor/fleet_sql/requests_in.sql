SELECT path, method,
                sumIf(delta, is_req) / {secs} AS rps,
                sumIf(delta, is_req AND is5xx) / {secs} AS err_rps,
                if(sumIf(delta, is_count) > 0, 1000 * sumIf(delta, is_sum) / sumIf(delta, is_count), 0) AS avg_ms
         FROM (
           SELECT lb['path'] AS path, lb['method'] AS method,
                  metric IN ({counters}) AS is_req, metric IN ({sums}) AS is_sum, metric IN ({counts}) AS is_count,
                  startsWith({code}, '5') AS is5xx, delta
           FROM ({inner})
         ) GROUP BY path, method ORDER BY rps DESC LIMIT 500